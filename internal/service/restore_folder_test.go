package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRestore_WritesNothingThroughALink: a restored file goes into a real folder
// of the working tree, and it replaces a link of its name, never the target.
func TestRestore_WritesNothingThroughALink(t *testing.T) {
	setup := func(t *testing.T) (env *testEnv, commit, outside string) {
		env = setupTestEnv(t)
		require.NoError(t, os.MkdirAll(filepath.Join(env.repo.Root(), "pkg"), 0o750))
		c := stageAndCommitFiles(t, env, "MGIT-10.1", "state", map[string]string{"pkg/a.txt": "v1\n"})
		outside = t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(outside, "a.txt"), []byte("KEEP"), 0o600))
		require.NoError(t, os.Remove(filepath.Join(env.repo.Root(), "pkg", "a.txt")))
		return env, c.CommitID, outside
	}
	kept := func(t *testing.T, outside string) {
		data, err := os.ReadFile(filepath.Join(outside, "a.txt")) //nolint:gosec // a t.TempDir path this test wrote
		require.NoError(t, err)
		assert.Equal(t, "KEEP", string(data))
	}
	t.Run("the_folder_is_a_link", func(t *testing.T) {
		env, commit, outside := setup(t)
		pkg := filepath.Join(env.repo.Root(), "pkg")
		require.NoError(t, os.Remove(pkg))
		require.NoError(t, os.Symlink(outside, pkg))

		_, err := newRestoreForEnv(env).RestoreFile(context.Background(), "pkg/a.txt", commit)

		kept(t, outside)
		require.Error(t, err)
	})
	t.Run("the_file_is_a_link", func(t *testing.T) {
		env, commit, outside := setup(t)
		file := filepath.Join(env.repo.Root(), "pkg", "a.txt")
		require.NoError(t, os.Symlink(filepath.Join(outside, "a.txt"), file))

		_, err := newRestoreForEnv(env).RestoreFile(context.Background(), "pkg/a.txt", commit)

		kept(t, outside)
		require.NoError(t, err)
		data, err := os.ReadFile(file) //nolint:gosec // a t.TempDir path this test wrote
		require.NoError(t, err)
		assert.Equal(t, "v1\n", string(data))
	})
}
