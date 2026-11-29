package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// storeFilesCommit stores a child of the branch tip holding exactly files.
func storeFilesCommit(t *testing.T, repo *Repository, files map[string]blobEntry) plumbing.Hash {
	t.Helper()
	tree, err := writeNestedTree(repo.repo.Storer, files)
	require.NoError(t, err)
	head, err := repo.Head()
	require.NoError(t, err)
	return storeCommitObject(t, repo, "stored files", tree, plumbing.NewHash(head))
}

func storeRegularFile(t *testing.T, repo *Repository, content string) blobEntry {
	t.Helper()
	hash, err := writeBlob(repo.repo.Storer, []byte(content))
	require.NoError(t, err)
	return blobEntry{hash: hash, mode: filemode.Regular}
}

func setBranch(t *testing.T, repo *Repository, name string, hash plumbing.Hash) {
	t.Helper()
	ref := plumbing.NewHashReference(plumbing.NewBranchReferenceName(name), hash)
	require.NoError(t, repo.repo.Storer.SetReference(ref))
}

func branchHash(t *testing.T, repo *Repository, name plumbing.ReferenceName) plumbing.Hash {
	t.Helper()
	ref, err := repo.repo.Storer.Reference(name)
	require.NoError(t, err)
	return ref.Hash()
}

// A commit that names a path mgit must not write is refused as a whole: nothing
// is written, inside or outside, and the branch stays.
// Refs: MGIT-9.2
func TestUnsafeTree_IsRefusedBeforeAnythingIsWritten(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		run  func(repo *Repository, branch string, unsafe plumbing.Hash, dest string) error
	}{
		{"checkout", func(repo *Repository, _ string, _ plumbing.Hash, _ string) error {
			return NewWorktreeStore(repo).Checkout(ctx, "unsafe")
		}},
		{"materialize a branch elsewhere", func(repo *Repository, _ string, _ plumbing.Hash, dest string) error {
			return NewWorktreeStore(repo).MaterializeBranchTo(ctx, "unsafe", dest)
		}},
		{"fast-forward", func(repo *Repository, branch string, unsafe plumbing.Hash, _ string) error {
			return NewMergeStore(repo).FastForward(ctx, branch, unsafe.String())
		}},
		{"delivered fast-forward", func(repo *Repository, branch string, unsafe plumbing.Hash, _ string) error {
			return NewMergeStore(repo).FastForwardDelivered(ctx, branch, unsafe.String())
		}},
	}
	paths := []struct{ kind, path, want string }{
		{"parent directory", "../outside.txt", `invalid path ".."`},
		{"store directory", ".mgit/planted.txt", "path is in an excluded directory"},
	}
	for _, tc := range cases {
		for _, bad := range paths {
			t.Run(tc.name+"/"+bad.kind, func(t *testing.T) {
				repo := initTestRepo(t)
				entry := storeRegularFile(t, repo, "content\n")
				// Many good files beside the bad one: writes happen in random
				// order, so a late refusal would leave some of them behind.
				files := map[string]blobEntry{bad.path: entry}
				for i := range 32 {
					files[fmt.Sprintf("added-%02d.txt", i)] = entry
				}
				unsafe := storeFilesCommit(t, repo, files)
				setBranch(t, repo, "unsafe", unsafe)
				head, err := repo.currentRef()
				require.NoError(t, err)
				dest := filepath.Join(t.TempDir(), "dest")

				assert.ErrorContains(t, tc.run(repo, head.Name().Short(), unsafe, dest), bad.want)

				assert.Equal(t, head.Hash(), branchHash(t, repo, head.Name()), "branch moved")
				written, err := filepath.Glob(filepath.Join(repo.Root(), "added-*.txt"))
				require.NoError(t, err)
				assert.Empty(t, written, "files were written")
				for _, path := range []string{
					filepath.Join(repo.Root(), "..", "outside.txt"),
					dest,
					filepath.Join(filepath.Dir(dest), "outside.txt"),
					filepath.Join(repo.Root(), ".mgit", "planted.txt"),
				} {
					assert.NoFileExists(t, path)
					assert.NoDirExists(t, path)
				}
			})
		}
	}
}

// A commit that names a file whose contents the store does not hold is reported
// by whatever has to read them.
// Refs: MGIT-9.2
func TestMissingContent_ReadersReportTheFailure(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)
	head, err := repo.currentRef()
	require.NoError(t, err)
	absent := plumbing.NewHash(absentHash)

	noBlob := storeFilesCommit(t, repo, map[string]blobEntry{"gone.txt": {hash: absent, mode: filemode.Regular}})
	setBranch(t, repo, "no-blob", noBlob)

	diffs := NewDiffStore(repo)
	worktrees := NewWorktreeStore(repo)
	tip := head.Hash().String()

	cases := []struct {
		name string
		want string
		run  func() error
	}{
		{"materialize a missing file", "load blob " + absentHash, func() error {
			return worktrees.MaterializeBranchTo(ctx, "no-blob", filepath.Join(t.TempDir(), "dest"))
		}},
		{"read a missing file", "gone.txt", func() error {
			_, err := NewCommitStore(repo).GetFileFromCommit(ctx, noBlob.String(), "gone.txt")
			return err
		}},
		{"patch with a missing file", "patch", func() error {
			_, err := diffs.PatchBetween(ctx, tip, noBlob.String())
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.ErrorContains(t, tc.run(), tc.want)
			assert.Equal(t, head.Hash(), branchHash(t, repo, head.Name()), "branch moved")
			_, err := os.Stat(filepath.Join(repo.Root(), "gone.txt"))
			assert.ErrorIs(t, err, os.ErrNotExist)
		})
	}
}
