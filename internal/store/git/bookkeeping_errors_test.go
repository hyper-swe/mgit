package git

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// blockPath puts a non-empty directory where a file belongs, so that writing,
// renaming onto and removing that path all fail.
func blockPath(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(path, "occupied"), 0o750))
}

// An operation that has to read a damaged staging record must say so and keep
// the record as it found it, so a staged selection is never silently replaced.
// Refs: MGIT-9.2
func TestDamagedStaging_OperationsFailAndKeepTheRecord(t *testing.T) {
	ctx := context.Background()
	operations := []struct {
		name string
		run  func(*Repository) error
	}{
		{"dirty check", func(r *Repository) error {
			_, err := r.DirtyPaths([]string{"kept.txt"})
			return err
		}},
		{"restore plan", func(r *Repository) error {
			head, err := r.Head()
			if err != nil {
				return err
			}
			_, _, err = r.ComputeRestoreDiffs(head)
			return err
		}},
		{"staged snapshot", func(r *Repository) error {
			_, err := r.StagedSnapshot()
			return err
		}},
		{"unstage", func(r *Repository) error {
			_, err := r.Unstage([]string{"kept.txt"})
			return err
		}},
		{"add one file", func(r *Repository) error {
			return NewWorktreeStore(r).Add(ctx, "kept.txt")
		}},
		{"add all", func(r *Repository) error {
			return NewWorktreeStore(r).Add(ctx, ".")
		}},
		{"status", func(r *Repository) error {
			_, err := NewWorktreeStore(r).Status(ctx)
			return err
		}},
		{"staged tree comparison", func(r *Repository) error {
			_, err := NewCommitStore(r).StagedTreeMatchesHead()
			return err
		}},
	}
	for _, op := range operations {
		t.Run(op.name, func(t *testing.T) {
			repo := initTestRepo(t)
			require.NoError(t, os.WriteFile(filepath.Join(repo.Root(), "kept.txt"), []byte("keep me\n"), 0o600))
			require.NoError(t, os.WriteFile(repo.stagingPath(), []byte("{not json"), 0o600))
			head, err := repo.Head()
			require.NoError(t, err)

			assert.ErrorContains(t, op.run(repo), "decode staging")

			record, err := os.ReadFile(repo.stagingPath())
			require.NoError(t, err)
			assert.Equal(t, "{not json", string(record))
			after, err := repo.Head()
			require.NoError(t, err)
			assert.Equal(t, head, after)
		})
	}
}

func TestBlockedStaging_ClearAndRestoreReportTheFailure(t *testing.T) {
	repo := initTestRepo(t)
	blockPath(t, repo.stagingPath())

	assert.ErrorContains(t, repo.ClearStaging(), "clear staging")
	assert.ErrorContains(t, repo.RestoreStaging([]string{"a.txt"}), "clear staging")
	assert.DirExists(t, filepath.Join(repo.stagingPath(), "occupied"))
}

// A bookkeeping write that cannot happen is reported, and the record written
// before it still reads back.
// Refs: MGIT-9.2
func TestBlockedApplyJournal_ReportsAndKeepsThePreviousJournal(t *testing.T) {
	repo := initTestRepo(t)
	first := ApplyJournal{Root: repo.Root()}
	require.NoError(t, repo.WriteApplyJournal(first))
	before, found, err := repo.ReadApplyJournal()
	require.NoError(t, err)
	require.True(t, found)
	blockPath(t, repo.applyJournalPath()+".tmp")

	assert.ErrorContains(t, repo.WriteApplyJournal(first), "write apply journal")

	after, found, err := repo.ReadApplyJournal()
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, before, after)
}

func TestBlockedApplyJournal_ClearReportsTheFailure(t *testing.T) {
	repo := initTestRepo(t)
	blockPath(t, repo.applyJournalPath())

	assert.ErrorContains(t, repo.ClearApplyJournal(), "clear apply journal")
	assert.ErrorContains(t, repo.WriteApplyJournal(ApplyJournal{Root: repo.Root()}), "read apply journal")
}

func TestBlockedBoundTask_ReportsAndKeepsThePreviousTask(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, WriteBoundTaskInStore(dir, "MGIT-1"))
	blockPath(t, filepath.Join(dir, boundTaskFileName+".tmp"))

	assert.ErrorContains(t, WriteBoundTaskInStore(dir, "MGIT-2"), "bound task: write")

	task, err := ReadBoundTaskInStore(dir)
	require.NoError(t, err)
	assert.Equal(t, "MGIT-1", task)
}

func TestBlockedBoundTask_ADirectoryInItsPlaceIsRefused(t *testing.T) {
	dir := t.TempDir()
	blockPath(t, filepath.Join(dir, boundTaskFileName))

	assert.ErrorContains(t, WriteBoundTaskInStore(dir, "MGIT-1"), "bound task: commit write")
	_, err := ReadBoundTaskInStore(dir)
	assert.ErrorContains(t, err, "is not a regular file")
}

func TestBlockedGeneratedList_ReportsAndKeepsThePreviousList(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, RecordGeneratedPaths(root, []string{"first.md"}))
	blockPath(t, generatedManifestPath(root)+".tmp")

	assert.ErrorContains(t, RecordGeneratedPaths(root, []string{"second.md"}), "generated manifest: write")

	paths, err := ReadGeneratedPaths(root)
	require.NoError(t, err)
	assert.Equal(t, []string{"first.md"}, paths)
}

// Records kept in a linked worktree's .mgit report why they were not written.
// Refs: MGIT-9.2
func TestBlockedWorktreeRecords_ReportTheFailure(t *testing.T) {
	repo := initTestRepo(t)
	owner := SandboxOwner{RepoRoot: repo.Root(), Task: "MGIT-1"}
	marker := func(root string) error {
		return NewWorktreeStore(repo).WriteWorktreeMarker(root, "task/MGIT-1", "MGIT-1")
	}

	t.Run("a file where the directory belongs", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, mgitDirName), []byte("x"), 0o600))

		assert.ErrorContains(t, marker(root), "worktree marker: mkdir")
		assert.ErrorContains(t, WriteSandboxOwner(root, owner), "sandbox owner: mkdir")
	})
	t.Run("a directory where each record belongs", func(t *testing.T) {
		root := t.TempDir()
		blockPath(t, filepath.Join(root, mgitDirName, worktreeMarkerName))
		blockPath(t, filepath.Join(root, mgitDirName, sandboxOwnerName))

		assert.ErrorContains(t, marker(root), "worktree marker: write")
		assert.ErrorContains(t, WriteSandboxOwner(root, owner), "sandbox owner: write")
		assert.ErrorContains(t, ClearSandboxOwner(root, "MGIT-1"), "read sandbox owner")
	})
}
