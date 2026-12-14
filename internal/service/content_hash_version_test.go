package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
)

func rowVersions(t *testing.T, env *testEnv, taskID string) map[string]int {
	t.Helper()
	rows, err := env.idx.GetTaskCommits(context.Background(), taskID)
	require.NoError(t, err)
	out := map[string]int{}
	for _, r := range rows {
		out[r.CommitHash] = r.ContentHashVersion
	}
	return out
}

// Every commit mgit writes records the formula behind its content_hash, and
// show/log surface it with the hash. Refs: ADR-002, MGIT-11.12.5
func TestContentHashVersion_CommitSquashAndRollback_RecordCurrentFormula(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	c := stageAndCommitFiles(t, env, "MGIT-40.1", "one", map[string]string{"f.txt": "one\n"})
	assert.Equal(t, model.ContentHashV2, c.ContentHashVersion)
	read, err := env.commit.GetCommit(ctx, c.CommitID)
	require.NoError(t, err)
	assert.Equal(t, model.ContentHashV2, read.ContentHashVersion)

	squashed, err := env.squash.SquashTask(ctx, SquashRequest{TaskID: "MGIT-40.1"})
	require.NoError(t, err)
	stageAndCommitFiles(t, env, "MGIT-40.2", "two", map[string]string{"g.txt": "two\n"})
	reverted, err := env.rollbk.RollbackTask(ctx, RollbackRequest{TaskID: "MGIT-40.2"})
	require.NoError(t, err)

	first := rowVersions(t, env, "MGIT-40.1")
	assert.Equal(t, model.ContentHashV2, first[c.CommitID])
	assert.Equal(t, model.ContentHashV2, first[squashed.CommitID])
	assert.Equal(t, model.ContentHashV2, rowVersions(t, env, "MGIT-40.2")[reverted.CommitID])
}

// A crash journal carries the formula of the hash it carries; one written by
// an earlier mgit has none and is recorded as legacy. Refs: MGIT-54
func TestRecoverPendingApply_KeepsContentHashVersion(t *testing.T) {
	tests := []struct {
		name    string
		version int
	}{
		{name: "current_journal", version: model.ContentHashV2},
		{name: "legacy_journal", version: model.ContentHashLegacy},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := setupTestEnv(t)
			ctx := context.Background()
			stageAndCommitFiles(t, env, "MGIT-41.1", "good", map[string]string{"f.txt": "good\n"})
			bad := stageAndCommitFiles(t, env, "MGIT-41.2", "bad", map[string]string{"f.txt": "bad\n"})
			inverse, err := gitstore.NewDiffStore(env.repo).DiffCommits(ctx, bad.CommitID, bad.ParentID)
			require.NoError(t, err)
			revert := &model.Commit{Message: "[MGIT:MGIT-41.2] Revert: crash sim (1 commits)", AgentID: "mgit-rollback"}
			hash, err := env.cs.CreateCommitFromDiffs(ctx, revert, inverse)
			require.NoError(t, err)
			require.NoError(t, env.repo.WriteApplyJournal(gitstore.ApplyJournal{
				Root: env.repo.Root(), CommitHash: hash,
				ContentHash: revert.ContentHash, ContentHashVersion: tt.version,
				Index: gitstore.ApplyIndexEntry{TaskID: "MGIT-41.2", AgentID: "mgit-rollback"},
				Diffs: inverse,
			}))

			require.NoError(t, RecoverPendingApply(ctx, env.repo, env.cs, env.idx))

			assert.Equal(t, tt.version, rowVersions(t, env, "MGIT-41.2")[hash])
		})
	}
}

// A bundle carries the formula with each hash. Refs: MGIT-11.12.5
func TestBundleImport_KeepsContentHashVersion(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	c := stageAndCommitFiles(t, env, "MGIT-42.1", "one", map[string]string{"f.txt": "one\n"})
	data, err := NewBundleService(env.idx, fixedClock()).Export(ctx, []string{"MGIT-42.1"})
	require.NoError(t, err)

	other := setupTestEnv(t)
	_, err = NewBundleService(other.idx, fixedClock()).Import(ctx, data, ImportReplace)
	require.NoError(t, err)

	assert.Equal(t, model.ContentHashV2, rowVersions(t, other, "MGIT-42.1")[c.CommitID])
}
