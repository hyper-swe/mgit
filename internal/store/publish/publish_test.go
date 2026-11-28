package publish

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCompetingEmptyDirectoryKeepsItsIdentity(t *testing.T) {
	root := t.TempDir()
	stage, dest := filepath.Join(root, "stage"), filepath.Join(root, "destination")
	require.NoError(t, os.Mkdir(stage, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(stage, "tracked"), []byte("ours"), 0600))
	require.NoError(t, os.Mkdir(dest, 0700))
	before, err := os.Stat(dest)
	require.NoError(t, err)
	require.Error(t, Directory(stage, dest))
	after, err := os.Stat(dest)
	require.NoError(t, err)
	require.True(t, os.SameFile(before, after))
	entries, err := os.ReadDir(dest)
	require.NoError(t, err)
	require.Empty(t, entries)
	contents, err := os.ReadFile(filepath.Join(stage, "tracked")) //nolint:gosec // fixed name inside t.TempDir
	require.NoError(t, err)
	require.Equal(t, "ours", string(contents))
}
