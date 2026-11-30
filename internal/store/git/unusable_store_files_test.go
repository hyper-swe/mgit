package git

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A file or folder in the store that exists but cannot be used is an error. It
// is never read as absent, empty or zero. Refs: MGIT-9.2, NFR-5

func TestObjectCounts_UnusableObjectsFolderIsNotZero(t *testing.T) {
	ctx := context.Background()

	t.Run("a file where the folder should be", func(t *testing.T) {
		repo := initTestRepo(t)
		objects := filepath.Join(repo.MgitDir(), "objects")
		require.NoError(t, os.Rename(objects, objects+".aside"))
		require.NoError(t, os.WriteFile(objects, []byte("not a folder"), 0o600))

		_, err := NewGCStore(repo).LooseObjectCount(ctx)

		require.ErrorContains(t, err, "read objects dir")
	})

	t.Run("an unreadable folder inside it", func(t *testing.T) {
		repo := initTestRepo(t)
		inner := filepath.Join(repo.MgitDir(), "objects", "zz")
		require.NoError(t, os.MkdirAll(inner, 0o750))
		denyAccess(t, inner, 0)
		gc := NewGCStore(repo)

		count, err := gc.LooseObjectCount(ctx)
		require.ErrorIs(t, err, os.ErrPermission)
		require.ErrorContains(t, err, "read object subdir zz")
		assert.Zero(t, count)

		size, err := gc.ObjectsDirSize(ctx)
		require.ErrorIs(t, err, os.ErrPermission)
		require.ErrorContains(t, err, "walk objects dir")
		assert.Zero(t, size)
	})
}

func TestBoundTask_UnreadableRecordIsNotUnbound(t *testing.T) {
	t.Run("the store path is a file", func(t *testing.T) {
		store := filepath.Join(t.TempDir(), "store")
		require.NoError(t, os.WriteFile(store, []byte("x"), 0o600))

		task, err := ReadBoundTaskInStore(store)

		require.ErrorContains(t, err, "inspect bound task")
		assert.Empty(t, task)
	})

	t.Run("the record cannot be opened", func(t *testing.T) {
		store := t.TempDir()
		require.NoError(t, WriteBoundTaskInStore(store, "MGIT-1"))
		denyAccess(t, filepath.Join(store, boundTaskFileName), 0)

		task, err := ReadBoundTaskInStore(store)

		require.ErrorIs(t, err, os.ErrPermission)
		require.ErrorContains(t, err, "open bound task")
		assert.Empty(t, task)
	})
}

func TestSandboxOwner_RefusalsAreReported(t *testing.T) {
	t.Run("no repository root", func(t *testing.T) {
		worktree := t.TempDir()

		err := WriteSandboxOwner(worktree, SandboxOwner{Task: "MGIT-1"})

		require.ErrorContains(t, err, "missing repo_root")
		assert.NoDirExists(t, filepath.Join(worktree, mgitDirName))
	})

	t.Run("the record cannot be removed", func(t *testing.T) {
		worktree := t.TempDir()
		require.NoError(t, WriteSandboxOwner(worktree, SandboxOwner{RepoRoot: "/repo", Task: "MGIT-1"}))
		dir := filepath.Join(worktree, mgitDirName)
		denyAccess(t, dir, 0o500)

		err := ClearSandboxOwner(worktree, "MGIT-1")

		require.ErrorIs(t, err, os.ErrPermission)
		require.ErrorContains(t, err, "sandbox owner: remove")
		assert.FileExists(t, filepath.Join(dir, sandboxOwnerName))
	})
}

// TestStaging_FailedSaveIsReported: the staged list is replaced by a rename;
// when the rename fails the caller is told. Refs: MGIT-9.2
func TestStaging_FailedSaveIsReported(t *testing.T) {
	repo := initTestRepo(t)
	if err := os.Remove(repo.stagingPath()); err != nil {
		require.ErrorIs(t, err, os.ErrNotExist)
	}
	require.NoError(t, os.MkdirAll(filepath.Join(repo.stagingPath(), "occupied"), 0o750))

	err := repo.saveStaging(&stagingState{Paths: []string{"a.txt"}})

	require.ErrorContains(t, err, "commit staging")
}

// TestWorkingFiles_UnreadableOnesStopTheComparison: neither an unreadable
// folder nor an unreadable file is left out of what is compared or hashed.
// Refs: MGIT-9.2
func TestWorkingFiles_UnreadableOnesStopTheComparison(t *testing.T) {
	t.Run("folder", func(t *testing.T) {
		repo := initTestRepo(t)
		writeFileMk(t, repo.Root(), "closed/a.txt", "a")
		denyAccess(t, filepath.Join(repo.Root(), "closed"), 0)

		changed, err := repo.UncommittedAgainst(map[string]string{})
		require.ErrorIs(t, err, os.ErrPermission)
		assert.Nil(t, changed)

		fingerprint, err := repo.WorkingTreeFingerprintForResync()
		require.ErrorIs(t, err, os.ErrPermission)
		assert.Empty(t, fingerprint)
	})

	t.Run("file", func(t *testing.T) {
		repo := initTestRepo(t)
		writeFileMk(t, repo.Root(), "closed.txt", "a")
		denyAccess(t, filepath.Join(repo.Root(), "closed.txt"), 0)

		// Only a path with a committed version has to be read to be compared.
		changed, err := repo.UncommittedAgainst(map[string]string{"closed.txt": "committed"})

		require.ErrorIs(t, err, os.ErrPermission)
		assert.Nil(t, changed)
	})
}
