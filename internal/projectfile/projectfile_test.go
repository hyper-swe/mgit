package projectfile

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/treefs"
)

func set(text string) func([]byte) ([]byte, error) {
	return func([]byte) ([]byte, error) { return []byte(text), nil }
}

func link(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("links unavailable: %v", err)
	}
}

func text(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // a t.TempDir path this test wrote
	require.NoError(t, err)
	return string(data)
}

func TestEdit_MakesAndRewritesAFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "dir", "file")
	require.NoError(t, Edit(root, "dir/file", set("one")))
	assert.Equal(t, "one", text(t, path))
	require.NoError(t, os.Chmod(path, 0o640)) //nolint:gosec // the mode under test

	require.NoError(t, Edit(root, "dir/file", func(old []byte) ([]byte, error) { return append(old, " two"...), nil }))

	assert.Equal(t, "one two", text(t, path))
	info, err := os.Stat(path)
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0o640), info.Mode().Perm(), "the mode is kept")
	}
}

func TestEdit_AFailureChangesNothing(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, Edit(root, "file", set("one")))
	failed := errors.New("no")
	err := Edit(root, "file", func([]byte) ([]byte, error) { return nil, failed })
	require.ErrorIs(t, err, failed)
	assert.Contains(t, err.Error(), "file")
	assert.Equal(t, "one", text(t, filepath.Join(root, "file")))
}

func TestEdit_AFolderIsNotReplaced(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "file"), 0o750))
	require.Error(t, Edit(root, "file", set("one")))
	assert.DirExists(t, filepath.Join(root, "file"))
}

func TestEdit_RefusesALinkToAnotherPlace(t *testing.T) {
	for target, want := range map[string]error{
		filepath.Join(t.TempDir(), "file"): treefs.ErrOutside,
		".git/config":                      ErrReserved,
		".GIT/config":                      ErrReserved,
		".mgit/config.json":                ErrReserved,
	} {
		t.Run(filepath.Base(filepath.Dir(target)), func(t *testing.T) {
			root := t.TempDir()
			link(t, target, filepath.Join(root, "file"))
			err := Edit(root, "file", set("one"))
			require.ErrorIs(t, err, want)
			assert.Contains(t, err.Error(), "file")
			entries, err := os.ReadDir(root)
			require.NoError(t, err)
			assert.Len(t, entries, 1, "nothing but the link is there")
		})
	}
}

// TestWrite_ALinkMadeAfterOpen: what is put in the way between reading and
// writing is replaced or refused, never written through.
func TestWrite_ALinkMadeAfterOpen(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	path, target := filepath.Join(root, "dir", "file"), filepath.Join(outside, "file")
	require.NoError(t, os.WriteFile(target, []byte("mine"), 0o600))

	t.Run("the_file", func(t *testing.T) {
		require.NoError(t, Edit(root, "dir/file", set("one")))
		file, err := Open(root, "dir/file")
		require.NoError(t, err)
		defer file.Close()
		require.NoError(t, os.Remove(path))
		link(t, target, path)
		require.NoError(t, file.Write([]byte("two")))
		assert.Equal(t, "two", text(t, path))
	})
	t.Run("the_folder", func(t *testing.T) {
		file, err := Open(root, "dir/file")
		require.NoError(t, err)
		defer file.Close()
		require.NoError(t, os.Rename(filepath.Join(root, "dir"), filepath.Join(root, "old")))
		link(t, outside, filepath.Join(root, "dir"))
		require.ErrorIs(t, file.Write([]byte("two")), treefs.ErrParent)
	})
	assert.Equal(t, "mine", text(t, target))
}

func TestOpen_SaysWhetherAFileIsLinked(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, Edit(root, "file", set("one")))
	link(t, "file", filepath.Join(root, "link"))
	for name, linked := range map[string]bool{"file": false, "link": true, "missing": false} {
		file, err := Open(root, name)
		require.NoError(t, err, name)
		file.Close()
		assert.Equal(t, linked, file.Linked, name)
		assert.Equal(t, name != "missing", file.Exists, name)
	}
}
