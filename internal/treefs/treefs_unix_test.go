//go:build unix

package treefs

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A pipe put in place of a folder or a file is refused without waiting for
// someone to open its other end.
func TestOpen_DoesNotWaitOnAPipe(t *testing.T) {
	tree, dir := openTree(t)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "folder"), 0o750))
	put(t, filepath.Join(dir, "file"), "OLD")
	folder, err := tree.root.Lstat("folder")
	require.NoError(t, err)
	file, err := tree.root.Lstat("file")
	require.NoError(t, err)
	for _, name := range []string{"folder", "file"} {
		require.NoError(t, os.Rename(filepath.Join(dir, name), filepath.Join(dir, name+"-moved")))
		require.NoError(t, syscall.Mkfifo(filepath.Join(dir, name), 0o600))
	}
	done := make(chan [2]error, 1)
	go func() {
		_, e1 := enterSeen(tree.root, "folder", folder)
		_, e2 := openSame(tree.root, "file", file)
		done <- [2]error{e1, e2}
	}()
	select {
	case errs := <-done:
		assert.ErrorIs(t, errs[0], ErrParent)
		assert.ErrorIs(t, errs[1], ErrChanged)
	case <-time.After(10 * time.Second):
		t.Fatal("the open waited on a pipe")
	}
}

// The path of such a tree is too long for the system, so it is made folder by
// folder. A tree at the limit is walked and cleared, one level more is refused.
func TestTree_DepthLimit(t *testing.T) {
	for _, depth := range []int{maxDepth, maxDepth + 1} {
		tree, dir := openTree(t)
		at, err := os.OpenRoot(dir)
		require.NoError(t, err)
		for range depth {
			require.NoError(t, at.Mkdir("d", 0o750))
			next, err := at.OpenRoot("d")
			require.NoError(t, err)
			require.NoError(t, at.Close())
			at = next
		}
		require.NoError(t, at.Close())
		visited := 0

		walkErr := tree.Walk(func(Entry) error { visited++; return nil })
		clearErr := tree.RemoveFolder("d")

		if depth == maxDepth {
			require.NoError(t, walkErr)
			assert.Equal(t, depth, visited)
			require.NoError(t, clearErr)
			continue
		}
		require.ErrorIs(t, walkErr, ErrTooDeep)
		assert.Less(t, len(walkErr.Error()), 400, "the message names the top only")
		require.ErrorIs(t, clearErr, ErrTooDeep)
	}
}

// Few folders with long names reach the path limit long before the depth limit.
func TestTree_PathLimit(t *testing.T) {
	const folders = 40
	folder := strings.Repeat("d", 100)
	for _, length := range []int{maxPath, maxPath + 1} {
		tree, dir := openTree(t)
		at, err := os.OpenRoot(dir)
		require.NoError(t, err)
		for range folders {
			require.NoError(t, at.Mkdir(folder, 0o750))
			next, err := at.OpenRoot(folder)
			require.NoError(t, err)
			require.NoError(t, at.Close())
			at = next
		}
		file := strings.Repeat("f", length-folders*(len(folder)+1))
		require.NoError(t, at.WriteFile(file, nil, 0o600))
		require.NoError(t, at.Close())
		longest := 0

		err = tree.Walk(func(e Entry) error { longest = max(longest, len(e.Path)); return nil })

		if length == maxPath {
			require.NoError(t, err)
			assert.Equal(t, maxPath, longest)
			continue
		}
		require.ErrorIs(t, err, ErrTooDeep)
		assert.Less(t, longest, maxPath, "the file beyond the limit is not visited")
		assert.Less(t, len(err.Error()), 400, "the message names the top only")
	}
}
