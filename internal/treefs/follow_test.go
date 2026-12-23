package treefs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTree_Follow(t *testing.T) {
	outside := t.TempDir()
	rows := []struct {
		name  string
		links map[string]string // path -> text; "TREE" stands for the tree's own path
		rel   string
		want  string // "" when Follow refuses
		err   error  // nil when any error will do
	}{
		{"no_link", nil, "dir/file", "dir/file", nil},
		{"a_missing_path", nil, "no/such/file", "no/such/file", nil},
		{"to_a_file_beside_it", map[string]string{"a": "file"}, "a", "file", nil},
		{"to_a_missing_file", map[string]string{"a": "new"}, "a", "new", nil},
		{"a_folder_link", map[string]string{"a": "dir"}, "a/file", "dir/file", nil},
		{"up_and_down_again", map[string]string{"dir/a": "../file"}, "dir/a", "file", nil},
		{"up_after_a_folder_link", map[string]string{"a": "dir/sub", "dir/sub/b": "../file"}, "a/b", "dir/file", nil},
		{"a_link_to_a_link", map[string]string{"a": "b", "b": "./dir//file"}, "a", "dir/file", nil},
		{"to_the_top", map[string]string{"a": "."}, "a/file", "file", nil},
		{"the_trees_own_path", map[string]string{"a": "TREE/dir"}, "a/file", "dir/file", nil},
		{"out_by_an_absolute_path", map[string]string{"a": outside}, "a/file", "", ErrOutside},
		{"out_by_a_relative_path", map[string]string{"dir/a": "../../x"}, "dir/a", "", ErrOutside},
		{"out_and_back_in", map[string]string{"a": "../tree/file"}, "a", "", ErrOutside},
		{"out_by_a_second_link", map[string]string{"a": "b", "b": outside}, "a", "", ErrOutside},
		{"a_circle", map[string]string{"a": "b", "b": "a"}, "a", "", nil},
		{"the_top_itself", map[string]string{"a": "."}, "a", "", ErrPath},
		{"below_a_file", nil, "file/x", "", ErrParent},
		{"a_path_that_climbs_out", nil, "../x", "", ErrPath},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			tree, dir := openTree(t)
			put(t, filepath.Join(dir, "file"), "x")
			put(t, filepath.Join(dir, "dir", "file"), "x")
			require.NoError(t, os.Mkdir(filepath.Join(dir, "dir", "sub"), 0o750))
			for name, target := range row.links {
				if rest, own := cutTree(target); own {
					target = dir + rest
				}
				if err := os.Symlink(filepath.FromSlash(target), filepath.Join(dir, filepath.FromSlash(name))); err != nil {
					t.Skipf("links unavailable: %v", err)
				}
			}

			got, err := tree.Follow(row.rel)

			assert.Equal(t, row.want, got)
			if row.want != "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			if row.err != nil {
				require.ErrorIs(t, err, row.err)
			}
		})
	}
}

func cutTree(target string) (rest string, own bool) {
	const mark = "TREE"
	if len(target) < len(mark) || target[:len(mark)] != mark {
		return "", false
	}
	return target[len(mark):], true
}

func TestTree_ReadFile(t *testing.T) {
	tree, dir := openTree(t)
	put(t, filepath.Join(dir, "dir", "file"), "text")

	data, err := tree.ReadFile("dir/file")
	require.NoError(t, err)
	assert.Equal(t, "text", string(data))

	_, err = tree.ReadFile("dir")
	require.Error(t, err)
	assert.False(t, errors.Is(err, fs.ErrNotExist))

	for _, missing := range []string{"none", "none/file"} {
		_, err = tree.ReadFile(missing)
		require.ErrorIs(t, err, fs.ErrNotExist, missing)
	}

	if err := os.Symlink("dir/file", filepath.Join(dir, "link")); err != nil {
		t.Skipf("links unavailable: %v", err)
	}
	_, err = tree.ReadFile("link")
	require.Error(t, err, "a link is not followed")
}
