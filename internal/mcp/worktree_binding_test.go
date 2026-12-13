package mcp

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gitstore "github.com/hyper-swe/mgit/internal/store/git"
	"github.com/hyper-swe/mgit/internal/store/index"
)

// setupWorktreeMCP builds a parent repository with one commit for MGIT-9.1, a
// linked worktree bound to MGIT-9.2, and a server opened on that worktree the
// way `mgit serve` opens one. It returns the server, the worktree's repository
// and its directory.
func setupWorktreeMCP(t *testing.T) (*Server, *gitstore.Repository, string) {
	t.Helper()
	ctx := context.Background()
	parent, parentRepo := setupTestMCPWithRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(parentRepo.Root(), "a.txt"), []byte("a\n"), 0o600))
	res, err := parent.commitTool(ctx, makeToolReq(map[string]any{"task_id": "MGIT-9.1", "message": "base"}))
	require.NoError(t, err)
	require.False(t, res.IsError, resultText(t, res))

	dest := filepath.Join(t.TempDir(), "wt")
	res, err = parent.worktreeAddTool(ctx, makeToolReq(map[string]any{"path": dest, "task_id": "MGIT-9.2"}))
	require.NoError(t, err)
	require.False(t, res.IsError, resultText(t, res))

	clock := fixedClock()
	linked, err := gitstore.OpenLinked(dest, parentRepo.MgitDir(), "task/MGIT-9.2", clock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = linked.Close() })
	idx, err := index.New(filepath.Join(parentRepo.MgitDir(), "index.db"), clock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = idx.Close() })
	require.NoError(t, os.WriteFile(filepath.Join(dest, "b.txt"), []byte("b\n"), 0o600))
	return NewServer(linked, idx), linked, dest
}

func branchHead(t *testing.T, repo *gitstore.Repository) string {
	t.Helper()
	head, err := repo.Head()
	require.NoError(t, err)
	return head
}

func TestMCPCommitTool_InWorktreeForOtherTask_RefusedAndWritesNothing(t *testing.T) {
	srv, repo, _ := setupWorktreeMCP(t)
	before := branchHead(t, repo)

	res, err := srv.commitTool(context.Background(), makeToolReq(map[string]any{
		"task_id": "MGIT-9.3", "message": "other",
	}))

	require.NoError(t, err)
	require.True(t, res.IsError, "accepted: %s", resultText(t, res))
	assert.Contains(t, resultText(t, res), "does not match worktree binding")
	assert.Equal(t, before, branchHead(t, repo))
}

func TestMCPCommitTool_InWorktreeWithoutTaskID_TakesBoundTask(t *testing.T) {
	srv, _, _ := setupWorktreeMCP(t)

	res, err := srv.commitTool(context.Background(), makeToolReq(map[string]any{"message": "mine"}))

	require.NoError(t, err)
	require.False(t, res.IsError, resultText(t, res))
	assert.Contains(t, resultText(t, res), "[MGIT:MGIT-9.2] mine")
}

func TestMCPRollbackTool_InWorktreeForOtherTask_RefusedAndWritesNothing(t *testing.T) {
	srv, repo, dest := setupWorktreeMCP(t)
	before := branchHead(t, repo)

	res, err := srv.rollbackTool(context.Background(), makeToolReq(map[string]any{"task_id": "MGIT-9.1"}))

	require.NoError(t, err)
	require.True(t, res.IsError, "accepted: %s", resultText(t, res))
	assert.Contains(t, resultText(t, res), "does not match worktree binding")
	assert.Equal(t, before, branchHead(t, repo))
	assert.FileExists(t, filepath.Join(dest, "a.txt"))
}

// A linked worktree keeps the base it forked from, so a server opened on one
// never resynchronizes it from a project git, whatever it finds there.
func TestMCPStatusTool_InWorktree_DoesNotResync(t *testing.T) {
	srv, repo, dest := setupWorktreeMCP(t)
	git, err := gogit.PlainInit(dest, false)
	require.NoError(t, err)
	wt, err := git.Worktree()
	require.NoError(t, err)
	_, err = wt.Add("b.txt")
	require.NoError(t, err)
	_, err = wt.Commit("project commit", &gogit.CommitOptions{
		Author: &object.Signature{Name: "t", Email: "t@example.invalid", When: fixedClock()()},
	})
	require.NoError(t, err)
	before := branchHead(t, repo)

	res, err := srv.statusTool(context.Background(), makeToolReq(map[string]any{}))

	require.NoError(t, err)
	require.False(t, res.IsError, resultText(t, res))
	assert.Equal(t, before, branchHead(t, repo))
}
