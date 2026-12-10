package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// rollbackToCommitFixture records three steps of one task:
// s1 adds a.txt and b.txt, s2 rewrites a.txt, s3 adds c.txt.
func rollbackToCommitFixture(t *testing.T, env *testEnv, task string) (s1, s2, s3 *model.Commit) {
	t.Helper()
	s1 = stageAndCommitFiles(t, env, task, "step one", map[string]string{"a.txt": "a1\n", "b.txt": "b1\n"})
	s2 = stageAndCommitFiles(t, env, task, "step two", map[string]string{"a.txt": "a2\n"})
	s3 = stageAndCommitFiles(t, env, task, "step three", map[string]string{"c.txt": "c3\n"})
	return s1, s2, s3
}

// Rolling back to a step returns the task to that step: the steps after it
// are undone, the step itself and the ones before it stay, and nothing is
// deleted from history. Refs: HSWE-17.82.2, FR-6.2, FR-6.3
func TestRollbackTask_ToCommit_UndoesOnlyLaterSteps(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	const task = "MGIT-82.2"
	s1, s2, s3 := rollbackToCommitFixture(t, env, task)

	revert, err := env.rollbk.RollbackTask(ctx, RollbackRequest{TaskID: task, SourceHash: s1.CommitID, Reason: "back to one"})
	require.NoError(t, err)

	assert.Equal(t, "a1\n", readWorking(t, env, "a.txt"), "a.txt returns to its content at the target step")
	assert.Equal(t, "b1\n", readWorking(t, env, "b.txt"), "the target step's own work stays")
	_, statErr := os.Stat(filepath.Join(env.repo.Root(), "c.txt"))
	assert.True(t, os.IsNotExist(statErr), "a file added after the target step is removed")

	for path, want := range map[string]string{"a.txt": "a1\n", "b.txt": "b1\n"} {
		got, err := env.cs.GetFileFromCommit(ctx, revert.CommitID, path)
		require.NoError(t, err)
		assert.Equal(t, want, string(got), "revert tree %s", path)
	}
	paths := map[string]model.DiffOperation{}
	for _, d := range revert.FileDiffs {
		paths[d.Path] = d.Operation
	}
	assert.Equal(t, map[string]model.DiffOperation{"a.txt": model.DiffModified, "c.txt": model.DiffDeleted}, paths)
	assert.Contains(t, revert.Message, "(2 commits", "the message counts the steps undone")

	records, err := env.idx.GetTaskCommits(ctx, task)
	require.NoError(t, err)
	hashes := map[string]bool{}
	for _, r := range records {
		hashes[r.CommitHash] = true
	}
	for _, c := range []*model.Commit{s1, s2, s3} {
		assert.True(t, hashes[c.CommitID], "append-only: %s stays recorded", c.Message)
	}
}

// Rolling back to the task's latest step has nothing to undo: it is refused
// and mints no commit. Refs: HSWE-17.82.2, FR-6.2
func TestRollbackTask_ToLatestCommit_NothingToUndo(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	const task = "MGIT-82.3"
	_, _, s3 := rollbackToCommitFixture(t, env, task)
	before, err := env.repo.Head()
	require.NoError(t, err)

	_, err = env.rollbk.RollbackTask(ctx, RollbackRequest{TaskID: task, SourceHash: s3.CommitID})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nothing to roll back")
	assert.Contains(t, err.Error(), "task ID and no hash", "the refusal names the way to undo every step")

	after, err := env.repo.Head()
	require.NoError(t, err)
	assert.Equal(t, before, after, "no commit is minted")
	assert.Equal(t, "a2\n", readWorking(t, env, "a.txt"), "disk is unchanged")
}

// A dry run to a step reports the same inverse as the real run and changes
// nothing. Refs: HSWE-17.82.2, FR-6.2
func TestRollbackTask_ToCommit_DryRun_NoChanges(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	const task = "MGIT-82.4"
	s1, _, _ := rollbackToCommitFixture(t, env, task)
	before, err := env.repo.Head()
	require.NoError(t, err)

	revert, err := env.rollbk.RollbackTask(ctx, RollbackRequest{TaskID: task, SourceHash: s1.CommitID, DryRun: true})
	require.NoError(t, err)
	require.Len(t, revert.FileDiffs, 2, "only the steps after the target are undone")

	after, err := env.repo.Head()
	require.NoError(t, err)
	assert.Equal(t, before, after)
	assert.Equal(t, "a2\n", readWorking(t, env, "a.txt"))
	assert.Equal(t, "c3\n", readWorking(t, env, "c.txt"))
}

// A step of the task that is not in the current branch's history cannot be
// a point to return to: the task's history here does not pass through it.
// The task commits A; branch b2 forks at A; the task commits B on main and
// C on b2. On b2, naming B is refused and nothing changes; it must not land
// the task at A. Refs: HSWE-17.82.2, FR-6.2
func TestRollbackTask_ToCommit_OffHistoryTarget_Refused(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	const task = "MGIT-82.5"
	stageAndCommitFiles(t, env, task, "step A", map[string]string{"a.txt": "a1\n"})
	_, err := env.branch.CreateNamedBranch(ctx, "b2")
	require.NoError(t, err)
	b := stageAndCommitFiles(t, env, task, "step B", map[string]string{"b.txt": "b1\n"})
	require.NoError(t, env.branch.SwitchBranch(ctx, "b2"))
	stageAndCommitFiles(t, env, task, "step C", map[string]string{"c.txt": "c1\n"})
	before, err := env.repo.Head()
	require.NoError(t, err)

	for _, dry := range []bool{true, false} {
		_, err = env.rollbk.RollbackTask(ctx, RollbackRequest{TaskID: task, SourceHash: b.CommitID, DryRun: dry})
		require.Error(t, err, "dry run %v", dry)
		assert.Contains(t, err.Error(), "not in the current branch's history", "dry run %v", dry)
	}

	after, err := env.repo.Head()
	require.NoError(t, err)
	assert.Equal(t, before, after, "no commit is minted")
	assert.Equal(t, "c1\n", readWorking(t, env, "c.txt"), "disk is unchanged")
}

// The squash artifact is recorded for the task but sits on task/<id>, not
// in the current branch's history, so it is not a step that follows the
// latest one: naming the latest step is still refused as the latest step,
// and the refusal says how to undo the whole task. Refs: HSWE-17.82.2
func TestRollbackTask_ToLatestCommit_AfterSquash_RefusedAsLatest(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	const task = "MGIT-82.6"
	_, _, s3 := rollbackToCommitFixture(t, env, task)
	_, err := env.squash.SquashTask(ctx, SquashRequest{TaskID: task})
	require.NoError(t, err)

	_, err = env.rollbk.RollbackTask(ctx, RollbackRequest{TaskID: task, SourceHash: s3.CommitID})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "it is the task's latest step")
	assert.Contains(t, err.Error(), "task ID and no hash", "the refusal names the way to undo every step")
}
