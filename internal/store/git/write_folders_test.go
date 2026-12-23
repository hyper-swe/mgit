package git

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// Everything the store writes or removes in a working tree goes through real
// folders of that tree only.

func storeBlob(t *testing.T, r *Repository, text string) plumbing.Hash {
	t.Helper()
	obj := r.repo.Storer.NewEncodedObject()
	obj.SetType(plumbing.BlobObject)
	w, err := obj.Writer()
	require.NoError(t, err)
	_, err = w.Write([]byte(text))
	require.NoError(t, err)
	require.NoError(t, w.Close())
	hash, err := r.repo.Storer.SetEncodedObject(obj)
	require.NoError(t, err)
	return hash
}

func storeTree(t *testing.T, r *Repository, entries ...object.TreeEntry) plumbing.Hash {
	t.Helper()
	obj := r.repo.Storer.NewEncodedObject()
	require.NoError(t, (&object.Tree{Entries: entries}).Encode(obj))
	hash, err := r.repo.Storer.SetEncodedObject(obj)
	require.NoError(t, err)
	return hash
}

func storeCommit(t *testing.T, r *Repository, tree plumbing.Hash) plumbing.Hash {
	t.Helper()
	who := object.Signature{Name: "t", Email: "t@example.com", When: fixedClock()()}
	obj := r.repo.Storer.NewEncodedObject()
	require.NoError(t, (&object.Commit{Author: who, Committer: who, Message: "m", TreeHash: tree}).Encode(obj))
	hash, err := r.repo.Storer.SetEncodedObject(obj)
	require.NoError(t, err)
	return hash
}

// elsewhere is a folder outside the tree with one file, a.txt.
func elsewhere(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("KEEP"), 0o600))
	return dir
}

// requireUnchanged fails unless dir still holds exactly what elsewhere made.
func requireUnchanged(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "nothing may be added or removed")
	data, err := os.ReadFile(filepath.Join(dir, "a.txt")) //nolint:gosec // a t.TempDir path this test wrote
	require.NoError(t, err)
	assert.Equal(t, "KEEP", string(data))
}

// TestWriteEntry_ALinkAndAFileBelowItsName writes both entries in both orders;
// neither order may leave the tree.
func TestWriteEntry_ALinkAndAFileBelowItsName(t *testing.T) {
	for _, name := range []string{"same", "SAME"} {
		for _, linkFirst := range []bool{true, false} {
			t.Run(name+map[bool]string{true: "_link_first", false: "_file_first"}[linkFirst], func(t *testing.T) {
				if name == "SAME" && !diskIgnoresCase(t) {
					t.Skip("NOT CHECKED here: this disk tells upper and lower case apart")
				}
				r, root, out := initTestRepo(t), t.TempDir(), elsewhere(t)
				link := blobEntry{hash: storeBlob(t, r, out), mode: filemode.Symlink}
				file := blobEntry{hash: storeBlob(t, r, "NEW"), mode: filemode.Regular}
				writeLink := func() error { return r.writeEntryToDir(root, name, link) }
				writeFile := func() error { return r.writeEntryToDir(root, "same/a.txt", file) }

				var first, second error
				if linkFirst {
					first, second = writeLink(), writeFile()
				} else {
					first, second = writeFile(), writeLink()
				}

				requireUnchanged(t, out)
				require.NoError(t, first)
				require.Error(t, second, "one name cannot be a link and a folder")
			})
		}
	}
}

func diskIgnoresCase(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Name"), nil, 0o600))
	_, err := os.Lstat(filepath.Join(dir, "name"))
	return err == nil
}

// TestStore_WritesNothingBelowALinkInTheTree covers each caller of the writer
// and of the removal, with a link where the path needs a folder.
func TestStore_WritesNothingBelowALinkInTheTree(t *testing.T) {
	ctx := context.Background()
	rows := map[string]func(t *testing.T, r *Repository, root string) error{
		"commit_onto_the_tree": func(t *testing.T, r *Repository, _ string) error {
			file := object.TreeEntry{Name: "a.txt", Mode: filemode.Regular, Hash: storeBlob(t, r, "NEW")}
			sub := storeTree(t, r, file)
			tip := storeCommit(t, r, storeTree(t, r,
				object.TreeEntry{Name: "0-first.txt", Mode: filemode.Regular, Hash: file.Hash},
				object.TreeEntry{Name: "pkg", Mode: filemode.Dir, Hash: sub}))
			return NewWorktreeStore(r).materializeCommit(tip, nil)
		},
		"removal_of_a_tracked_file": func(t *testing.T, r *Repository, _ string) error {
			tip := storeCommit(t, r, storeTree(t, r))
			return NewWorktreeStore(r).materializeCommit(tip, map[string]blobEntry{"pkg/a.txt": {}})
		},
		"diffs_that_add": func(t *testing.T, r *Repository, _ string) error {
			return r.MaterializeDiffs([]model.FileDiff{
				{Path: "0-first.txt", Operation: model.DiffAdded, NewHash: storeBlob(t, r, "NEW").String()},
				{Path: "pkg/a.txt", Operation: model.DiffModified, NewHash: storeBlob(t, r, "NEW").String()}})
		},
		"diffs_that_delete": func(_ *testing.T, r *Repository, _ string) error {
			return r.MaterializeDiffs([]model.FileDiff{{Path: "pkg/a.txt", Operation: model.DiffDeleted}})
		},
		"branch_into_another_folder": func(t *testing.T, r *Repository, root string) error {
			sub := storeTree(t, r, object.TreeEntry{Name: "a.txt", Mode: filemode.Regular, Hash: storeBlob(t, r, "NEW")})
			tip := storeCommit(t, r, storeTree(t, r, object.TreeEntry{Name: "pkg", Mode: filemode.Dir, Hash: sub}))
			require.NoError(t, r.repo.Storer.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName("b"), tip)))
			return NewWorktreeStore(r).MaterializeBranchTo(ctx, "b", root)
		},
	}
	for name, do := range rows {
		t.Run(name, func(t *testing.T) {
			r, out := initTestRepo(t), elsewhere(t)
			root := r.Root()
			if name == "branch_into_another_folder" {
				root = t.TempDir()
			}
			require.NoError(t, os.Symlink(out, filepath.Join(root, "pkg")))

			err := do(t, r, root)

			requireUnchanged(t, out)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "pkg")
			_, statErr := os.Lstat(filepath.Join(root, "0-first.txt"))
			assert.ErrorIs(t, statErr, os.ErrNotExist, "nothing is written when one path is refused")
		})
	}
}

// TestSeedInclude_CopiesNothingBelowALink: the copied files obey the same rule.
func TestSeedInclude_CopiesNothingBelowALink(t *testing.T) {
	r, dest, out := initTestRepo(t), t.TempDir(), elsewhere(t)
	require.NoError(t, os.MkdirAll(filepath.Join(r.Root(), "pkg"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(r.Root(), "pkg", "a.txt"), []byte("NEW"), 0o600))
	require.NoError(t, os.Symlink(out, filepath.Join(dest, "pkg")))

	err := r.copyWorkingFileToDir(dest, "pkg/a.txt")

	requireUnchanged(t, out)
	require.Error(t, err)
}

// TestMaterialize_AFolderAndALinkMayTradePlaces: the old entries go first, so a
// commit may turn a tracked link into a folder and a folder into a link.
func TestMaterialize_AFolderAndALinkMayTradePlaces(t *testing.T) {
	r := initTestRepo(t)
	pkg := filepath.Join(r.Root(), "pkg")
	text := storeBlob(t, r, "TEXT")
	link := object.TreeEntry{Name: "pkg", Mode: filemode.Symlink, Hash: storeBlob(t, r, "real")}
	folder := object.TreeEntry{Name: "pkg", Mode: filemode.Dir,
		Hash: storeTree(t, r, object.TreeEntry{Name: "a.txt", Mode: filemode.Regular, Hash: text})}
	require.NoError(t, os.Mkdir(filepath.Join(r.Root(), "real"), 0o750))
	ws := NewWorktreeStore(r)
	asLink := map[string]blobEntry{"pkg": {hash: link.Hash, mode: filemode.Symlink}}
	asFolder := map[string]blobEntry{"pkg/a.txt": {hash: text, mode: filemode.Regular}}

	require.NoError(t, ws.materializeCommit(storeCommit(t, r, storeTree(t, r, link)), nil))
	target, err := os.Readlink(pkg)
	require.NoError(t, err)
	assert.Equal(t, "real", target)

	require.NoError(t, ws.materializeCommit(storeCommit(t, r, storeTree(t, r, folder)), asLink))
	info, err := os.Lstat(pkg)
	require.NoError(t, err)
	assert.True(t, info.IsDir())
	_, err = os.Lstat(filepath.Join(r.Root(), "real", "a.txt"))
	require.ErrorIs(t, err, os.ErrNotExist)

	require.NoError(t, ws.materializeCommit(storeCommit(t, r, storeTree(t, r, link)), asFolder))
	target, err = os.Readlink(pkg)
	require.NoError(t, err)
	assert.Equal(t, "real", target)
}

// TestValidateRelPath_RefusesTheStoreInAnyCase: on some disks these names are
// the store itself.
func TestValidateRelPath_RefusesTheStoreInAnyCase(t *testing.T) {
	for _, path := range []string{".MGIT/x", "sub/.Mgit/x", ".GIT/x", "MGIT~1/x", ".mgit /x", ".m\u200cgit/x"} {
		assert.Error(t, validateRelPath(path), path)
	}
	assert.NoError(t, validateRelPath("mgit/x"))
}

// TestMaterialize_AnUntrackedFileInAnotherSpelling: on a disk that ignores case,
// a new path of a commit may name a file that nobody tracks. That file stays.
func TestMaterialize_AnUntrackedFileInAnotherSpelling(t *testing.T) {
	if !diskIgnoresCase(t) {
		t.Skip("NOT CHECKED here: this disk tells upper and lower case apart")
	}
	r := initTestRepo(t)
	readme := object.TreeEntry{Name: "readme", Mode: filemode.Regular, Hash: storeBlob(t, r, "NEW")}
	tip := storeCommit(t, r, storeTree(t, r, readme))
	writeFile(t, r, "README", "MINE")
	ws := NewWorktreeStore(r)

	err := ws.materializeCommit(tip, nil)

	requireContent(t, r.Root(), "README", "MINE")
	require.ErrorContains(t, err, "README")

	// The same file, tracked: the commit renames it.
	require.NoError(t, ws.materializeCommit(tip, map[string]blobEntry{"README": {}}))
	requireContent(t, r.Root(), "readme", "NEW")
}

// TestAdd_LeavesTheStoreOutInAnyCase: a folder that some disk takes for the
// store or the repository is not project content.
func TestAdd_LeavesTheStoreOutInAnyCase(t *testing.T) {
	if diskIgnoresCase(t) {
		t.Skip("NOT CHECKED here: on this disk the folder is the store itself")
	}
	r := initTestRepo(t)
	writeFile(t, r, ".MGIT/x", "text")
	writeFile(t, r, "sub/.Mgit/x", "text")
	writeFile(t, r, "kept.txt", "text")

	files, err := NewWorktreeStore(r).Status(context.Background())

	require.NoError(t, err)
	require.Len(t, files, 1)
	assert.Equal(t, "kept.txt", files[0].Path)
}

// TestMaterialize_ALinkAndAFolderWithOneName: a commit whose tree holds both
// cannot be written, and nothing outside the working tree changes.
func TestMaterialize_ALinkAndAFolderWithOneName(t *testing.T) {
	r, out := initTestRepo(t), elsewhere(t)
	folder := storeTree(t, r, object.TreeEntry{Name: "a.txt", Mode: filemode.Regular, Hash: storeBlob(t, r, "NEW")})
	tip := storeCommit(t, r, storeTree(t, r,
		object.TreeEntry{Name: "same", Mode: filemode.Symlink, Hash: storeBlob(t, r, out)},
		object.TreeEntry{Name: "same", Mode: filemode.Dir, Hash: folder}))

	err := NewWorktreeStore(r).materializeCommit(tip, nil)

	requireUnchanged(t, out)
	require.Error(t, err)
}
