package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// From a worktree bound to one task, a squash of another task is refused and
// writes no branch for it, as a commit or rollback there is. Refs: MGIT-177.4
func TestWorktree_SquashWithAnotherTaskID_Refused(t *testing.T) {
	root := projectWithGit(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, "base.txt"), []byte("base\n"), 0o600))
	require.NoError(t, runCLI(t, "commit", "-a", "-m", "a step", "--task-id", "MGIT-81"))
	wt := filepath.Join(t.TempDir(), "wt")
	require.NoError(t, runCLI(t, "worktree", "add", wt, "--task-id", "MGIT-82"))
	t.Chdir(wt)

	err := runCLI(t, "squash", "--task-id", "MGIT-81")

	require.ErrorIs(t, err, model.ErrTaskMismatch)
	branches, _, err := runCLICap(t, "branch")
	require.NoError(t, err)
	assert.NotContains(t, branches, "task/MGIT-81")
}
