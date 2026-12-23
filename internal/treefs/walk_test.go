package treefs

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTree_Walk(t *testing.T) {
	tree, dir := openTree(t)
	put(t, filepath.Join(dir, "b", "file"), "TEXT")
	put(t, filepath.Join(dir, "skipped", "file"), "TEXT")
	put(t, filepath.Join(dir, "c"), "TEXT")
	require.NoError(t, os.Symlink("b", filepath.Join(dir, "a")))
	var paths []string

	err := tree.Walk(func(e Entry) error {
		paths = append(paths, e.Path)
		switch {
		case e.Path == "skipped":
			return fs.SkipDir
		case e.Path == "a":
			target, err := e.Readlink()
			assert.Equal(t, "b", target)
			_, openErr := e.Open()
			assert.Error(t, openErr, "a link is not opened")
			return err
		case e.Info.IsDir():
			return nil
		}
		f, err := e.Open()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(f)
		assert.Equal(t, "TEXT", string(data))
		return errors.Join(err, f.Close())
	})

	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b", "b/file", "c", "skipped"}, paths, "a link to a folder is not entered")
}

// An entry replaced during the walk is not read, and a folder is not entered.
func TestTree_Walk_AnEntryReplacedMeanwhile(t *testing.T) {
	tree, dir := openTree(t)
	put(t, filepath.Join(dir, "file"), "OLD")
	put(t, filepath.Join(dir, "other"), "OTHER")
	require.NoError(t, tree.Walk(func(e Entry) error {
		if e.Path != "file" {
			return nil
		}
		require.NoError(t, os.Remove(filepath.Join(dir, "file")))
		require.NoError(t, os.Symlink("other", filepath.Join(dir, "file")))
		_, err := e.Open()
		assert.ErrorIs(t, err, ErrChanged)
		return nil
	}))

	put(t, filepath.Join(dir, "folder", "x"), "X")
	put(t, filepath.Join(dir, "elsewhere", "y"), "Y")
	err := tree.Walk(func(e Entry) error {
		assert.NotEqual(t, "folder/y", e.Path)
		if e.Path == "folder" {
			require.NoError(t, os.Rename(filepath.Join(dir, "folder"), filepath.Join(dir, "moved")))
			require.NoError(t, os.Symlink("elsewhere", filepath.Join(dir, "folder")))
		}
		return nil
	})
	assert.ErrorIs(t, err, ErrParent)
}
