package git

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// denyAccess sets path to a mode that refuses the access a test is about, and
// restores the earlier mode afterwards so the temporary directory can be
// cleaned up. Permission bits do not bind root, and Windows has none.
func denyAccess(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs permission bits that bind the user running the test")
	}
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.NoError(t, os.Chmod(path, mode))
	t.Cleanup(func() { _ = os.Chmod(path, info.Mode().Perm()) })
}

func headOf(t *testing.T, repo *Repository) string {
	t.Helper()
	head, err := repo.Head()
	require.NoError(t, err)
	return head
}

func requireContent(t *testing.T, root, rel, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) //nolint:gosec // G304: a file inside the test's own directory
	require.NoError(t, err)
	require.Equal(t, want, string(got), rel)
}

func TestUnreadableWorkingFile_IsReportedAndNothingIsRecorded(t *testing.T) {
	repo := initTestRepo(t)
	ctx := context.Background()
	writeAndCommit(t, repo, "MGIT-9", map[string]string{"tracked.txt": "v1\n"})
	worktree := NewWorktreeStore(repo)
	writeFile(t, repo, "tracked.txt", "v2\n")
	require.NoError(t, worktree.Add(ctx, "tracked.txt"))
	before := headOf(t, repo)
	denyAccess(t, filepath.Join(repo.Root(), "tracked.txt"), 0o000)

	_, err := worktree.Status(ctx)
	assert.ErrorContains(t, err, "read working file tracked.txt")

	snapshots := NewSnapshotStore(repo)
	_, err = snapshots.Capture(ctx, "MGIT-9", repo.Now())
	assert.ErrorContains(t, err, "tracked.txt")
	taken, err := snapshots.List(ctx, "MGIT-9")
	require.NoError(t, err)
	assert.Empty(t, taken, "a snapshot that could not read every file is not recorded")

	_, err = NewCommitStore(repo).CreateCommit(ctx, makeTestModelCommit(t, "MGIT-9"))
	assert.ErrorContains(t, err, "read working file tracked.txt")
	assert.Equal(t, before, headOf(t, repo), "an unreadable staged file is not committed as a deletion")
}

func TestInit_UnreadableExistingContentIsReported(t *testing.T) {
	for _, tc := range []struct {
		name, deny, want string
	}{
		{"a file", "src/secret.txt", "src/secret.txt"},
		{"a directory", "src", "src"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			seedProjectGit(t, root)
			require.NoError(t, os.MkdirAll(filepath.Join(root, "src"), 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(root, "src", "secret.txt"), []byte("x\n"), 0o600))
			denyAccess(t, filepath.Join(root, filepath.FromSlash(tc.deny)), 0o000)

			repo, err := Init(root, fixedClock())
			if repo != nil {
				t.Cleanup(func() { _ = repo.Close() })
			}
			require.ErrorContains(t, err, "record the existing tree as the base")
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestUnreadableWorkingDirectory_StopsStatusCleanAndSnapshot(t *testing.T) {
	repo := initTestRepo(t)
	ctx := context.Background()
	writeFile(t, repo, "locked/inner.txt", "inner\n")
	writeFile(t, repo, "untracked.txt", "keep me\n")
	denyAccess(t, filepath.Join(repo.Root(), "locked"), 0o000)
	worktree := NewWorktreeStore(repo)

	_, err := worktree.Status(ctx)
	assert.ErrorContains(t, err, "locked")
	clean, dirty, err := worktree.IsClean(ctx)
	assert.ErrorContains(t, err, "locked", "a tree that cannot be listed is not reported clean")
	assert.False(t, clean)
	assert.Empty(t, dirty)
	assert.ErrorContains(t, worktree.Clean(ctx), "locked")
	requireContent(t, repo.Root(), "untracked.txt", "keep me\n")
	_, err = NewSnapshotStore(repo).Capture(ctx, "MGIT-9", repo.Now())
	assert.ErrorContains(t, err, "locked")
}

func TestSeedIncludes_UnreadableSourcesAreReported(t *testing.T) {
	for _, tc := range []struct {
		name, include, deny, want string
	}{
		{"the include list", "build\n", ".mgit/" + seedIncludeFileName, "open seed-include"},
		{"a directory under an included directory", "build\n", "build/locked", "walk seed subtree build"},
		{"a directory a pattern has to search", "*.bin\n", "build/locked", "locked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := initTestRepo(t)
			writeAndCommit(t, repo, "MGIT-9", map[string]string{".gitignore": "build/\n"})
			writeFile(t, repo, "build/locked/out.bin", "bin\n")
			require.NoError(t, os.WriteFile(filepath.Join(repo.MgitDir(), seedIncludeFileName), []byte(tc.include), 0o600))
			denyAccess(t, filepath.Join(repo.Root(), filepath.FromSlash(tc.deny)), 0o000)

			err := NewWorktreeStore(repo).MaterializeBranchTo(context.Background(), "main", t.TempDir())
			require.ErrorContains(t, err, "seed-include")
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestSeedCopy_RefusesAPathOutsideTheProject(t *testing.T) {
	repo := initTestRepo(t)
	dest := filepath.Join(t.TempDir(), "dest")
	require.NoError(t, os.MkdirAll(dest, 0o750))

	require.Error(t, repo.copyWorkingFileToDir(dest, "../outside.txt"))
	_, _, err := repo.workingFileContent("../outside.txt")
	require.Error(t, err)
	entries, err := os.ReadDir(dest)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestClean_ReportsAFileItCannotRemove(t *testing.T) {
	repo := initTestRepo(t)
	writeFile(t, repo, "held/untracked.txt", "still here\n")
	denyAccess(t, filepath.Join(repo.Root(), "held"), 0o500)

	err := NewWorktreeStore(repo).Clean(context.Background())
	require.ErrorContains(t, err, "clean held/untracked.txt")
	requireContent(t, repo.Root(), "held/untracked.txt", "still here\n")
}

func TestCheckout_ReportsAPathItCannotReplaceOrRemove(t *testing.T) {
	// branchWith returns a repository on main whose branch "other" differs by
	// the files committed on it.
	branchWith := func(t *testing.T, onMain, onOther map[string]string) (*Repository, string) {
		t.Helper()
		repo := initTestRepo(t)
		ctx := context.Background()
		base := writeAndCommit(t, repo, "MGIT-9", onMain)
		require.NoError(t, NewBranchStore(repo).CreateBranch(ctx, &model.Branch{Name: "other", HeadCommit: base}))
		require.NoError(t, NewWorktreeStore(repo).Checkout(ctx, "other"))
		writeAndCommit(t, repo, "MGIT-9", onOther)
		require.NoError(t, NewWorktreeStore(repo).Checkout(ctx, "main"))
		return repo, headOf(t, repo)
	}

	t.Run("an untracked file where the branch needs a directory", func(t *testing.T) {
		repo, before := branchWith(t, map[string]string{"a.txt": "a\n"}, map[string]string{"dir/f.txt": "f\n"})
		// The first checkout back to main leaves the emptied directory.
		require.NoError(t, os.Remove(filepath.Join(repo.Root(), "dir")))
		writeFile(t, repo, "dir", "mine\n")

		err := NewWorktreeStore(repo).Checkout(context.Background(), "other")
		require.ErrorContains(t, err, "mkdir for dir/f.txt")
		requireContent(t, repo.Root(), "dir", "mine\n")
		assert.Equal(t, before, headOf(t, repo))
	})

	t.Run("a directory that does not accept a new file", func(t *testing.T) {
		repo, before := branchWith(t, map[string]string{"dir/old.txt": "o\n"}, map[string]string{"dir/new.txt": "n\n"})
		denyAccess(t, filepath.Join(repo.Root(), "dir"), 0o500)

		err := NewWorktreeStore(repo).Checkout(context.Background(), "other")
		require.ErrorContains(t, err, "dir/")
		assert.Equal(t, before, headOf(t, repo))
		requireContent(t, repo.Root(), "dir/old.txt", "o\n")
	})
}

func TestWriteEntry_ReportsADirectoryThatDoesNotAcceptTheEntry(t *testing.T) {
	repo := initTestRepo(t)
	hash, err := writeBlob(repo.repo.Storer, []byte("target"))
	require.NoError(t, err)
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "held"), 0o750))
	denyAccess(t, filepath.Join(root, "held"), 0o500)

	err = repo.writeEntryToDir(root, "held/file", blobEntry{hash: hash, mode: filemode.Regular})
	assert.ErrorContains(t, err, "write working file held/file")
	err = repo.writeEntryToDir(root, "held/link", blobEntry{hash: hash, mode: filemode.Symlink})
	assert.ErrorContains(t, err, "write symlink held/link")
	entries, err := os.ReadDir(filepath.Join(root, "held"))
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestUnknownCommit_IsNamedByParentAndFileQueries(t *testing.T) {
	commits := NewCommitStore(initTestRepo(t))

	_, err := commits.Parents(context.Background(), absentHash)
	require.ErrorIs(t, err, model.ErrCommitNotFound)
	_, err = commits.GetFileFromCommit(context.Background(), absentHash, "a.txt")
	require.ErrorIs(t, err, model.ErrCommitNotFound)
}

func TestAdd_ReportsAnUnreadableHeadWhenAPathIsNotOnDisk(t *testing.T) {
	repo := initTestRepo(t)
	pointHeadAt(t, repo, plumbing.NewHash(absentHash))

	err := NewWorktreeStore(repo).Add(context.Background(), "gone.txt")
	require.ErrorIs(t, err, plumbing.ErrObjectNotFound,
		"an unreadable HEAD is not reported as an unknown path")
}

// deliveredRepo returns a linked worktree on a task branch whose tip adds
// files, fast-forwarded and checked out.
func deliveredRepo(t *testing.T) (*Repository, *MergeStore, string) {
	t.Helper()
	repo := initTestRepo(t)
	ctx := context.Background()
	base := createCommitWithFile(t, repo, "base.txt", "base\n", "MGIT-9")
	const branch = "task/MGIT-9"
	require.NoError(t, NewBranchStore(repo).CreateBranch(ctx, &model.Branch{Name: branch, HeadCommit: base}))
	require.NoError(t, os.MkdirAll(filepath.Join(repo.Root(), "dir"), 0o750))
	tip := createCommitWithFile(t, repo, "dir/child.txt", "child\n", "MGIT-9")
	native := t.TempDir()
	require.NoError(t, NewWorktreeStore(repo).WriteWorktreeMarker(native, branch, "MGIT-9"))
	require.NoError(t, os.WriteFile(filepath.Join(native, "base.txt"), []byte("base\n"), 0o600))
	linked, err := OpenLinked(native, repo.MgitDir(), branch, repo.clock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = linked.Close() })
	merges := NewMergeStore(linked)
	require.NoError(t, merges.FastForwardDelivered(ctx, branch, tip))
	require.NoError(t, merges.VerifyDelivered(ctx, tip), "the fixture starts out delivered")
	return linked, merges, tip
}

func TestVerifyDelivered_ReportsWhatNoLongerReadsBack(t *testing.T) {
	t.Run("a delivered file is gone", func(t *testing.T) {
		linked, merges, tip := deliveredRepo(t)
		require.NoError(t, os.Remove(filepath.Join(linked.Root(), "base.txt")))

		err := merges.VerifyDelivered(context.Background(), tip)
		require.ErrorIs(t, err, os.ErrNotExist)
		assert.ErrorContains(t, err, "native delivery read-back base.txt")
	})
	t.Run("a delivered directory became a link", func(t *testing.T) {
		linked, merges, tip := deliveredRepo(t)
		elsewhere := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(elsewhere, "child.txt"), []byte("child\n"), 0o600))
		require.NoError(t, os.Remove(filepath.Join(linked.Root(), "dir", "child.txt")))
		require.NoError(t, os.Remove(filepath.Join(linked.Root(), "dir")))
		require.NoError(t, os.Symlink(elsewhere, filepath.Join(linked.Root(), "dir")))

		var conflict *ProjectionConflictError
		require.ErrorAs(t, merges.VerifyDelivered(context.Background(), tip), &conflict)
		assert.Equal(t, "dir", conflict.Path)
	})
	t.Run("a delivered directory cannot be searched", func(t *testing.T) {
		linked, merges, tip := deliveredRepo(t)
		denyAccess(t, filepath.Join(linked.Root(), "dir"), 0o000)

		require.ErrorIs(t, merges.VerifyDelivered(context.Background(), tip), os.ErrPermission)
	})
}

func TestProjectionConflict_RefusesALinkTargetThatIsNotAPath(t *testing.T) {
	for name, linkText := range map[string]string{
		"too long":          strings.Repeat("a", 4097),
		"holds a null byte": "a\x00b",
	} {
		t.Run(name, func(t *testing.T) {
			repo := initTestRepo(t)
			hash, err := writeBlob(repo.repo.Storer, []byte(linkText))
			require.NoError(t, err)

			err = NewMergeStore(repo).projectionConflict("link",
				map[string]blobEntry{"link": {hash: hash, mode: filemode.Symlink}})
			require.ErrorContains(t, err, "invalid symlink target at link")
		})
	}
}

func TestGeneratedList_FailuresNameTheList(t *testing.T) {
	t.Run("nothing to record writes nothing", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, RecordGeneratedPaths(root, nil))
		_, err := os.Lstat(filepath.Join(root, mgitDirName))
		assert.ErrorIs(t, err, os.ErrNotExist)
	})
	t.Run("the store directory is a file", func(t *testing.T) {
		store := filepath.Join(t.TempDir(), mgitDirName)
		require.NoError(t, os.WriteFile(store, []byte("x"), 0o600))
		assert.ErrorContains(t, writeManifestIn(store, []string{"a"}), "generated manifest: mkdir")
	})
	t.Run("a directory stands where the list goes", func(t *testing.T) {
		store := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(store, generatedFileName, "child"), 0o750))
		assert.ErrorContains(t, writeManifestIn(store, []string{"a"}), "generated manifest: commit write")
	})
	t.Run("the worktree path is a file", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "not-a-directory")
		require.NoError(t, os.WriteFile(root, []byte("x"), 0o600))
		paths, err := ReadGeneratedPathsNoFollow(root)
		assert.ErrorContains(t, err, "inspect ")
		assert.Empty(t, paths)
	})
	for name, deny := range map[string]string{
		"the list cannot be opened":      filepath.Join(mgitDirName, generatedFileName),
		"the directory cannot be opened": mgitDirName,
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			require.NoError(t, RecordGeneratedPaths(root, []string{"a"}))
			denyAccess(t, filepath.Join(root, deny), 0o000)
			paths, err := ReadGeneratedPathsNoFollow(root)
			assert.ErrorIs(t, err, os.ErrPermission)
			assert.Empty(t, paths)
		})
	}
}
