package treefs

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTree_ReplaceFileAndUpdateFile(t *testing.T) {
	tree, dir := openTree(t)
	file, other := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	require.NoError(t, os.WriteFile(file, []byte("OLD"), 0o600))
	require.NoError(t, os.Chmod(file, 0o700)) //nolint:gosec // the mode is what this test is about
	require.NoError(t, os.Link(file, other))

	require.NoError(t, tree.UpdateFile("a", strings.NewReader("UPDATED"), 0o600))
	assert.Equal(t, "UPDATED", text(t, other), "the same file is written")
	if runtime.GOOS != "windows" {
		info, err := os.Stat(file)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(), "the mode is kept")
	}

	require.NoError(t, tree.ReplaceFile("a", strings.NewReader("NEW"), 0o600))
	assert.Equal(t, "UPDATED", text(t, other), "the other name keeps the old file")

	require.NoError(t, tree.UpdateFile("new/c", strings.NewReader("C"), 0o600))
	assert.Equal(t, "C", text(t, filepath.Join(dir, "new", "c")))
}

func TestTree_HoldsOnlyAndRemoveFolder(t *testing.T) {
	tree, dir := openTree(t)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "top", "sub", "empty"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "top", "sub", "x"), nil, 0o600))
	none := func(string) bool { return false }

	only, err := tree.HoldsOnly("top", none)
	require.NoError(t, err)
	assert.False(t, only)
	only, err = tree.HoldsOnly("top", func(path string) bool { return path == "top/sub/x" })
	require.NoError(t, err)
	assert.True(t, only)
	require.Error(t, tree.RemoveFolder("top"))
	assert.FileExists(t, filepath.Join(dir, "top", "sub", "x"))

	require.NoError(t, tree.RemoveFolder("top/sub/x"), "not a folder: left alone")
	require.NoError(t, tree.Remove("top/sub/x"))
	require.NoError(t, tree.RemoveFolder("top"))
	assert.NoDirExists(t, filepath.Join(dir, "top"))
	require.NoError(t, tree.RemoveFolder("top"), "already gone")
}

func TestTree_Spelling(t *testing.T) {
	tree, dir := openTree(t)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "Dir"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Dir", "File"), nil, 0o600))
	for _, rel := range []string{"Dir", "Dir/File", "missing", "Dir/File/below"} {
		name, _, err := tree.Spelling(rel)
		require.NoError(t, err, rel)
		assert.Empty(t, name, rel)
	}
	if _, err := os.Lstat(filepath.Join(dir, "dir")); err != nil {
		t.Skip("the rest is NOT CHECKED here: this disk tells upper and lower case apart")
	}
	name, folder, err := tree.Spelling("dir")
	require.NoError(t, err)
	assert.Equal(t, "Dir", name)
	assert.True(t, folder)
	name, folder, err = tree.Spelling("Dir/file")
	require.NoError(t, err)
	assert.Equal(t, "Dir/File", name)
	assert.False(t, folder)
}
