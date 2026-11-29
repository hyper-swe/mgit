package git

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/hyper-swe/mgit/internal/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// When HEAD names a branch that does not exist, operations that need the branch
// say that HEAD cannot be resolved.
// Refs: MGIT-9.2
func TestHeadOnAMissingBranch_OperationsReportIt(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)
	missing := plumbing.NewSymbolicReference(plumbing.HEAD, plumbing.NewBranchReferenceName("missing"))
	require.NoError(t, repo.repo.Storer.SetReference(missing))
	main := plumbing.NewBranchReferenceName("main")
	before := branchHash(t, repo, main)

	cases := []struct {
		name string
		want string
		run  func() error
	}{
		{"list commits", "list commits", func() error {
			_, err := NewCommitStore(repo).ListCommits(ctx)
			return err
		}},
		{"fast-forward", "fast-forward: resolve HEAD", func() error {
			return NewMergeStore(repo).FastForward(ctx, "main", before.String())
		}},
		{"checkout", "checkout main: resolve HEAD", func() error {
			return NewWorktreeStore(repo).Checkout(ctx, "main")
		}},
		{"scan for nested repositories", "nested-repo scan", func() error {
			_, err := NewWorktreeStore(repo).RecordedNestedRepos(ctx)
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.ErrorContains(t, tc.run(), tc.want)
			assert.Equal(t, before, branchHash(t, repo, main), "branch moved")
		})
	}
}

// A request that cannot be honored is refused with the reason.
// Refs: MGIT-9.2
func TestInvalidRequests_AreRefusedWithTheReason(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)
	snapshots := NewSnapshotStore(repo)

	_, err := snapshots.Capture(ctx, "", fixedClock()())
	assert.ErrorContains(t, err, "task ID must not be empty")

	_, err = snapshots.Prune(ctx, "MGIT-1", -1)
	assert.ErrorContains(t, err, "keep must not be negative")

	_, err = snapshots.Materialize(ctx, "no-such-snapshot", t.TempDir())
	assert.ErrorIs(t, err, model.ErrSnapshotNotFound)

	snapshot, err := snapshots.Capture(ctx, "MGIT-1", fixedClock()())
	require.NoError(t, err)
	occupied := filepath.Join(t.TempDir(), "a-file")
	require.NoError(t, os.WriteFile(occupied, []byte("keep me\n"), 0o600))
	_, err = snapshots.Materialize(ctx, snapshot.ID, occupied)
	assert.ErrorContains(t, err, "read destination")
	got, err := os.ReadFile(occupied) //nolint:gosec // test path
	require.NoError(t, err)
	assert.Equal(t, "keep me\n", string(got))

	_, _, err = repo.ProjectionRecoveryCheckpoint("../outside")
	assert.ErrorContains(t, err, "path escapes project root")

	_, err = CommitFromObjectData([]byte("tree not-a-hash\nauthor"))
	assert.ErrorContains(t, err, "decode commit object")

	_, err = NewCommitStore(repo).Parents(ctx, absentHash)
	assert.Error(t, err)

	assert.Contains(t, (&ProjectionDivergenceError{HostTip: absentHash}).Error(), "guest base none")
}

// A change set that deletes a file the branch does not have is a conflict, and
// no commit is made.
// Refs: MGIT-9.2
func TestCommitFromDiffs_DeletingAnAbsentFileIsAConflict(t *testing.T) {
	repo := initTestRepo(t)
	before, err := repo.Head()
	require.NoError(t, err)
	task, err := model.ParseTaskID("MGIT-1")
	require.NoError(t, err)

	_, err = NewCommitStore(repo).CreateCommitFromDiffs(context.Background(),
		&model.Commit{TaskID: task, Message: "delete", AgentID: "agent"},
		[]model.FileDiff{{Path: "never-existed.txt", Operation: model.DiffDeleted, OldHash: absentHash}})

	assert.ErrorIs(t, err, model.ErrContentConflict)
	after, err := repo.Head()
	require.NoError(t, err)
	assert.Equal(t, before, after, "a commit was made")
}

// Cleaning removes untracked files only: a modified tracked file and its edit
// stay.
// Refs: MGIT-9.2
func TestClean_KeepsAModifiedTrackedFile(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)
	tracked := filepath.Join(repo.Root(), "tracked.txt")
	untracked := filepath.Join(repo.Root(), "untracked.txt")
	commit := storeFilesCommit(t, repo, map[string]blobEntry{"tracked.txt": storeRegularFile(t, repo, "committed\n")})
	pointHeadAt(t, repo, commit)
	require.NoError(t, os.WriteFile(tracked, []byte("edited\n"), 0o600))
	require.NoError(t, os.WriteFile(untracked, []byte("scratch\n"), 0o600))

	require.NoError(t, NewWorktreeStore(repo).Clean(ctx))

	got, err := os.ReadFile(tracked) //nolint:gosec // test path
	require.NoError(t, err)
	assert.Equal(t, "edited\n", string(got))
	assert.NoFileExists(t, untracked)
}
