package treefs

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openTree(t *testing.T) (*Tree, string) {
	t.Helper()
	dir := t.TempDir()
	tree, err := Open(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tree.Close() })
	return tree, dir
}

func put(t *testing.T, path, text string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

func text(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // a t.TempDir path this test wrote
	require.NoError(t, err)
	return string(data)
}

func TestClean(t *testing.T) {
	for in, want := range map[string]string{"a": "a", "a/./b": "a/b", "a//b/": "a/b", "a/../b": "b", "..a": "..a"} {
		got, err := Clean(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got)
	}
	for _, in := range []string{"", ".", "a/..", "..", "../a", "a/../../b", "/a"} {
		_, err := Clean(in)
		assert.ErrorIs(t, err, ErrPath, "%q", in)
	}
}

// Every operation refuses a path whose folder is a link or a file, names that
// folder, and changes nothing.
func TestTree_RefusesAFolderThatIsNotAFolder(t *testing.T) {
	operations := map[string]func(*Tree, string) error{
		"write": func(tr *Tree, p string) error { return tr.WriteFile(p, strings.NewReader("NEW"), 0o700) },
		"link":  func(tr *Tree, p string) error { return tr.WriteLink(p, "x") },
		"remove": func(tr *Tree, p string) error {
			return tr.Remove(p)
		},
		"empty": func(tr *Tree, p string) error { return tr.Empty(p) },
		"lstat": func(tr *Tree, p string) error { _, err := tr.Lstat(p); return err },
		"list":  func(tr *Tree, p string) error { _, err := tr.ReadDir(p); return err },
	}
	folders := map[string]func(t *testing.T, dir, outside string) string{
		"link_out": func(t *testing.T, dir, outside string) string {
			require.NoError(t, os.Symlink(outside, filepath.Join(dir, "top", "f")))
			return filepath.Join(outside, "a")
		},
		"link_in": func(t *testing.T, dir, _ string) string {
			put(t, filepath.Join(dir, "top", "real", "a"), "KEEP")
			require.NoError(t, os.Symlink("real", filepath.Join(dir, "top", "f")))
			return filepath.Join(dir, "top", "real", "a")
		},
		"file": func(t *testing.T, dir, _ string) string {
			put(t, filepath.Join(dir, "top", "f"), "KEEP")
			return filepath.Join(dir, "top", "f")
		},
	}
	for folder, arrange := range folders {
		for operation, do := range operations {
			t.Run(folder+"/"+operation, func(t *testing.T) {
				tree, dir := openTree(t)
				outside := t.TempDir()
				put(t, filepath.Join(outside, "a"), "KEEP")
				require.NoError(t, os.Mkdir(filepath.Join(dir, "top"), 0o750))
				kept := arrange(t, dir, outside)

				err := do(tree, "top/f/a")

				var parent *ParentError
				require.ErrorAs(t, err, &parent)
				assert.Equal(t, "top/f", parent.Folder)
				assert.ErrorIs(t, err, ErrParent)
				assert.Equal(t, "KEEP", text(t, kept))
				info, err := os.Stat(kept)
				require.NoError(t, err)
				assert.Equal(t, fs.FileMode(0o600), info.Mode().Perm())
			})
		}
	}
}

func TestTree_WriteFile(t *testing.T) {
	tree, dir := openTree(t)
	put(t, filepath.Join(dir, "old"), "a longer old text")
	put(t, filepath.Join(dir, "target"), "KEEP")
	require.NoError(t, os.Symlink("target", filepath.Join(dir, "link")))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "empty"), 0o750))
	put(t, filepath.Join(dir, "full", "work"), "KEEP")
	before, err := os.Stat(filepath.Join(dir, "old"))
	require.NoError(t, err)

	for _, rel := range []string{"old", "link", "empty", "new/deep/file"} {
		require.NoError(t, tree.WriteFile(rel, strings.NewReader("NEW"), 0o750), rel)
		info, err := os.Lstat(filepath.Join(dir, rel))
		require.NoError(t, err)
		assert.Equal(t, fs.FileMode(0o750), info.Mode(), "%s must be a regular file with the given mode", rel)
		assert.Equal(t, "NEW", text(t, filepath.Join(dir, rel)))
	}
	after, err := os.Stat(filepath.Join(dir, "old"))
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after), "a file is rewritten in place")
	assert.Equal(t, "KEEP", text(t, filepath.Join(dir, "target")))
	require.Error(t, tree.WriteFile("full", strings.NewReader("NEW"), 0o600))
	assert.Equal(t, "KEEP", text(t, filepath.Join(dir, "full", "work")))
}

func TestTree_LinkRemoveAndEmpty(t *testing.T) {
	tree, dir := openTree(t)
	put(t, filepath.Join(dir, "target"), "KEEP")

	require.NoError(t, tree.WriteLink("sub/link", "../target"))
	require.NoError(t, tree.Empty("sub/link"), "a link is left alone")
	assert.Equal(t, "KEEP", text(t, filepath.Join(dir, "target")))
	names, err := tree.ReadDir("sub")
	require.NoError(t, err)
	assert.Equal(t, []string{"link"}, names)
	require.NoError(t, tree.WriteLink("sub/link", "other"))
	got, err := os.Readlink(filepath.Join(dir, "sub", "link"))
	require.NoError(t, err)
	assert.Equal(t, "other", got)

	require.NoError(t, tree.Empty("target"))
	assert.Empty(t, text(t, filepath.Join(dir, "target")))
	for _, rel := range []string{"target", "sub/link", "never", "no/such/folder"} {
		require.NoError(t, tree.Empty(rel), rel)
		require.NoError(t, tree.Remove(rel), rel)
		_, err := os.Lstat(filepath.Join(dir, rel))
		assert.ErrorIs(t, err, fs.ErrNotExist)
	}
}

// The entry is replaced after it was seen and before it is opened.
func TestOpen_RefusesAnEntryReplacedAfterItWasSeen(t *testing.T) {
	t.Run("folder", func(t *testing.T) {
		tree, dir := openTree(t)
		require.NoError(t, os.Mkdir(filepath.Join(dir, "f"), 0o750))
		require.NoError(t, os.Mkdir(filepath.Join(dir, "other"), 0o750))
		seen, err := tree.root.Lstat("f")
		require.NoError(t, err)
		require.NoError(t, os.Rename(filepath.Join(dir, "f"), filepath.Join(dir, "moved")))
		require.NoError(t, os.Symlink("other", filepath.Join(dir, "f")))

		_, err = enterSeen(tree.root, "f", seen)

		assert.ErrorIs(t, err, ErrParent)
	})
	t.Run("file", func(t *testing.T) {
		tree, dir := openTree(t)
		put(t, filepath.Join(dir, "f"), "OLD")
		put(t, filepath.Join(dir, "other"), "KEEP")
		seen, err := tree.root.Lstat("f")
		require.NoError(t, err)
		require.NoError(t, os.Rename(filepath.Join(dir, "f"), filepath.Join(dir, "moved")))
		require.NoError(t, os.Symlink("other", filepath.Join(dir, "f")))

		_, err = openSame(tree.root, "f", seen)

		assert.ErrorIs(t, err, ErrChanged)
		assert.Equal(t, "KEEP", text(t, filepath.Join(dir, "other")))
	})
}

func TestTree_CreateKeepsWhatIsThere(t *testing.T) {
	create := map[string]func(*Tree, string) error{
		"file": func(tr *Tree, p string) error { return tr.CreateFile(p, strings.NewReader("NEW"), 0o600) },
		"link": func(tr *Tree, p string) error { return tr.CreateLink(p, "NEW") },
	}
	for name, do := range create {
		t.Run(name, func(t *testing.T) {
			tree, dir := openTree(t)
			put(t, filepath.Join(dir, "file"), "KEEP")
			require.NoError(t, os.Symlink("nowhere", filepath.Join(dir, "link")))
			put(t, filepath.Join(dir, "full", "deep", "work"), "KEEP")
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "empty", "deep"), 0o750))

			require.ErrorIs(t, do(tree, "file"), fs.ErrExist)
			require.ErrorIs(t, do(tree, "link"), fs.ErrExist)
			require.Error(t, do(tree, "full"))
			require.NoError(t, do(tree, "empty"))
			require.NoError(t, do(tree, "new/one"))

			assert.Equal(t, "KEEP", text(t, filepath.Join(dir, "file")))
			target, err := os.Readlink(filepath.Join(dir, "link"))
			require.NoError(t, err)
			assert.Equal(t, "nowhere", target)
			_, err = os.Lstat(filepath.Join(dir, "nowhere"))
			require.ErrorIs(t, err, fs.ErrNotExist)
			assert.Equal(t, "KEEP", text(t, filepath.Join(dir, "full", "deep", "work")))
		})
	}
}
