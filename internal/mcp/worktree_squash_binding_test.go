package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPSquashTool_InWorktreeForOtherTask_Refused(t *testing.T) {
	srv, _, _ := setupWorktreeMCP(t)

	res, err := srv.squashTool(context.Background(), makeToolReq(map[string]any{"task_id": "MGIT-9.1"}))

	require.NoError(t, err)
	require.True(t, res.IsError, "accepted: %s", resultText(t, res))
	assert.Contains(t, resultText(t, res), "does not match worktree binding")
}
