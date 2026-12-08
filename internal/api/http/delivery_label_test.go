package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	gitstore "github.com/hyper-swe/mgit/internal/store/git"
	"github.com/hyper-swe/mgit/internal/store/index"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The task-commits endpoint says which ledger rows reached the host.
// Refs: MGIT-323.6
func TestDeliveryLabel_TaskCommitsEndpoint(t *testing.T) {
	dir := t.TempDir()
	clock := fixedClock()
	repo, err := gitstore.Init(dir, clock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	idx, err := index.New(filepath.Join(dir, ".mgit", "index.db"), clock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = idx.Close() })
	for _, row := range []index.TaskCommitInsert{
		{TaskID: "LBL-1", CommitHash: "host", Position: 0, Origin: index.OriginHost},
		{TaskID: "LBL-1", CommitHash: "pending", Position: 1, Origin: index.OriginLand},
		{TaskID: "LBL-1", CommitHash: "legacy", Position: 2},
	} {
		require.NoError(t, idx.AppendTaskCommit(context.Background(), row))
	}

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/tasks/LBL-1/commits", nil)
	rec := httptest.NewRecorder()
	NewServer(repo, idx, clock).Echo().ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var rows []map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &rows))
	got := map[any]any{}
	for _, row := range rows {
		got[row["commit_hash"]] = row["delivery"]
	}
	assert.Equal(t, map[any]any{"host": "delivered", "pending": "undelivered", "legacy": "unknown"}, got)
}
