package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `mgit rollback --commit <step>` returns the task to that step, and its dry
// run says which steps it would undo and which files it would change.
// Refs: HSWE-17.82.2, FR-6.2
func TestRollbackCLI_ToCommit_DryRunListsStepsAndFiles(t *testing.T) {
	projectWithGit(t)
	wt := filepath.Join(t.TempDir(), "wt")
	require.NoError(t, runCLI(t, "worktree", "add", wt, "--task-id", "MGIT-822"))
	t.Chdir(wt)
	write := func(rel, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(wt, rel), []byte(body), 0o600))
	}
	write("a.txt", "a1\n")
	write("b.txt", "b1\n")
	require.NoError(t, runCLI(t, "commit", "-a", "-m", "step one keeps"))
	s1 := lastCommitShort(t)
	write("a.txt", "a2\n")
	require.NoError(t, runCLI(t, "commit", "-a", "-m", "step two rewrites"))
	s2 := lastCommitShort(t)
	write("c.txt", "c3\n")
	require.NoError(t, runCLI(t, "commit", "-a", "-m", "step three adds"))
	s3 := lastCommitShort(t)

	preview, _, err := runCLICap(t, "rollback", "--commit", s1, "--dry-run")
	require.NoError(t, err)
	for _, want := range []string{s2, "step two rewrites", s3, "step three adds", "modified: a.txt", "deleted: c.txt"} {
		assert.Contains(t, preview, want, "dry run must list it\n%s", preview)
	}
	for _, not := range []string{"step one keeps", "b.txt"} {
		assert.NotContains(t, preview, not, "the target step and its files are not undone\n%s", preview)
	}
	got, err := os.ReadFile(filepath.Join(wt, "a.txt")) //nolint:gosec // G304: test-owned path
	require.NoError(t, err)
	assert.Equal(t, "a2\n", string(got), "a dry run changes nothing")

	_, _, err = runCLICap(t, "rollback", "--commit", s1)
	require.NoError(t, err)
	got, err = os.ReadFile(filepath.Join(wt, "a.txt")) //nolint:gosec // G304: test-owned path
	require.NoError(t, err)
	assert.Equal(t, "a1\n", string(got), "a.txt returns to the target step")
	_, err = os.Stat(filepath.Join(wt, "b.txt"))
	assert.NoError(t, err, "the target step's own file stays")
	_, err = os.Stat(filepath.Join(wt, "c.txt"))
	assert.True(t, os.IsNotExist(err), "the later step's file is removed")
	log, _, err := runCLICap(t, "log", "--oneline")
	require.NoError(t, err)
	assert.True(t, strings.Contains(log, s2) && strings.Contains(log, s3), "append-only: undone steps stay in history")
}
