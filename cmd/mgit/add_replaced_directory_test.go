//go:build darwin || linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// MGIT-280, on the real binary: a tracked directory becomes a file. `add .` and
// commit succeed, the task's diff and squash work, and the store passes fsck.
func TestAddAfterADirectoryBecameAFile_CLI(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	require.True(t, ok)
	cli := filepath.Join(t.TempDir(), "mgit")
	build := exec.CommandContext(t.Context(), "go", "build", "-buildvcs=false", "-o", cli, "./cmd/mgit") //nolint:gosec // G204: fixed build target and test-owned output
	build.Dir = filepath.Clean(filepath.Join(filepath.Dir(source), "..", ".."))
	out, err := build.CombinedOutput()
	require.NoError(t, err, string(out))
	root := t.TempDir()
	liveLandCommand(t, root, cli, "init", "--no-agent-files")
	dir := filepath.Join(root, "d")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a"), []byte("inside\n"), 0o600))
	liveLandCommand(t, root, cli, "add", ".")
	liveLandCommand(t, root, cli, "commit", "--task-id", "DIR-1", "-m", "a file in d")
	require.NoError(t, os.RemoveAll(dir))
	require.NoError(t, os.WriteFile(dir, []byte("now a file\n"), 0o600))

	liveLandCommand(t, root, cli, "add", ".")
	liveLandCommand(t, root, cli, "commit", "--task-id", "DIR-1", "-m", "d is a file")

	diff := liveLandCommand(t, root, cli, "diff", "--task-id", "DIR-1")
	assert.Contains(t, diff, "+now a file")
	patch := liveLandCommand(t, root, cli, "squash", "--task-id", "DIR-1", "--to-git")
	assert.Contains(t, patch, "+now a file")
	assert.NotContains(t, patch, "+inside", "the net change leaves nothing under d")

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed: the store was not checked with git fsck")
	}
	fsck := exec.CommandContext(t.Context(), "git", "--git-dir", filepath.Join(root, ".mgit"), "fsck", "--strict") //nolint:gosec // G204: fixed arguments on a test-owned store
	report, err := fsck.CombinedOutput()
	require.NoError(t, err, string(report))
	assert.NotContains(t, string(report), "duplicateEntries")
}
