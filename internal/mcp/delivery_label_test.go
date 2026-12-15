package mcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	mcptypes "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gitstore "github.com/hyper-swe/mgit/internal/store/git"
	"github.com/hyper-swe/mgit/internal/store/index"
)

// Both MCP tools that return a task's ledger rows say which reached the host,
// and the verify tool says how many did not. Refs: MGIT-323.6
func TestDeliveryLabel_LogExportAndVerifyTools(t *testing.T) {
	dir := t.TempDir()
	clock := fixedClock()
	repo, err := gitstore.Init(dir, clock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	idx, err := index.New(filepath.Join(dir, ".mgit", "index.db"), clock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = idx.Close() })
	head, err := repo.Head()
	require.NoError(t, err)
	ctx := context.Background()
	for _, row := range []index.TaskCommitInsert{
		{TaskID: "LBL-1", CommitHash: "host", Position: 0, Origin: index.OriginHost},
		{TaskID: "LBL-1", CommitHash: "pending", Position: 1, Origin: index.OriginLand},
		{TaskID: "LBL-1", CommitHash: "legacy", Position: 2},
		{TaskID: "LBL-3", CommitHash: head, Position: 0},
	} {
		require.NoError(t, idx.AppendTaskCommit(ctx, row))
	}
	srv := NewServer(repo, idx)

	want := map[any]any{"host": "delivered", "pending": "undelivered", "legacy": "unknown"}
	for name, tool := range map[string]func(context.Context, mcptypes.CallToolRequest) (*mcptypes.CallToolResult, error){
		"mgit_log": srv.logTool, "mgit_export": srv.exportTool,
	} {
		res, err := tool(ctx, makeToolReq(map[string]any{"task_id": "LBL-1"}))
		require.NoError(t, err)
		require.False(t, res.IsError, inProcResultText(t, res))
		var rows []map[string]any
		require.NoError(t, json.Unmarshal([]byte(inProcResultText(t, res)), &rows))
		got := map[any]any{}
		for _, row := range rows {
			got[row["commit_hash"]] = row["delivery"]
		}
		assert.Equal(t, want, got, name)
	}

	res, err := srv.verifyTool(ctx, makeToolReq(map[string]any{"task_id": "LBL-3"}))
	require.NoError(t, err)
	require.False(t, res.IsError, inProcResultText(t, res))
	assert.Contains(t, inProcResultText(t, res), "Task LBL-3: 0 verified, 1 not checked (diffs not stored)")
	assert.Contains(t, inProcResultText(t, res), "1 of 1 ledger rows are not delivered")
}
