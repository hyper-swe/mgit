package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/service"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
	"github.com/hyper-swe/mgit/internal/store/index"
)

func postJSON(t *testing.T, srv *Server, route, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, route, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Echo().ServeHTTP(rec, req)
	return rec
}

// setupWorktreeServer builds a parent repository with one commit for MGIT-9.1,
// a linked worktree bound to MGIT-9.2, and a REST server opened on that
// worktree the way `mgit serve` opens one.
func setupWorktreeServer(t *testing.T) (*Server, *gitstore.Repository) {
	t.Helper()
	ctx := context.Background()
	clock := fixedClock()
	parent, parentRepo := setupTestServerWithRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(parentRepo.Root(), "a.txt"), []byte("a\n"), 0o600))
	rec := postJSON(t, parent, "/api/v1/commits", `{"task_id":"MGIT-9.1","message":"base","stage_all":true}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	idx, err := index.New(filepath.Join(parentRepo.MgitDir(), "index.db"), clock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = idx.Close() })
	worktrees := service.NewWorktreeService(idx,
		service.NewBranchService(parentRepo, gitstore.NewBranchStore(parentRepo), idx),
		gitstore.NewWorktreeStore(parentRepo), clock)
	dest := filepath.Join(t.TempDir(), "wt")
	_, err = worktrees.Add(ctx, model.WorktreeAddOptions{Path: dest, TaskID: "MGIT-9.2"})
	require.NoError(t, err)

	linked, err := gitstore.OpenLinked(dest, parentRepo.MgitDir(), "task/MGIT-9.2", clock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = linked.Close() })
	require.NoError(t, os.WriteFile(filepath.Join(dest, "b.txt"), []byte("b\n"), 0o600))
	return NewServer(linked, idx, clock), linked
}

func TestRESTWrites_InWorktreeForOtherTask_ConflictAndNothingWritten(t *testing.T) {
	tests := []struct {
		name, route, body string
	}{
		{"commit", "/api/v1/commits", `{"task_id":"MGIT-9.3","message":"other","stage_all":true}`},
		{"rollback", "/api/v1/rollback", `{"task_id":"MGIT-9.1"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, repo := setupWorktreeServer(t)
			before, err := repo.Head()
			require.NoError(t, err)

			rec := postJSON(t, srv, tt.route, tt.body)

			assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), "does not match worktree binding")
			after, err := repo.Head()
			require.NoError(t, err)
			assert.Equal(t, before, after)
		})
	}
}

func TestRESTCommit_InWorktreeWithoutTaskID_TakesBoundTask(t *testing.T) {
	srv, _ := setupWorktreeServer(t)

	rec := postJSON(t, srv, "/api/v1/commits", `{"message":"mine","stage_all":true}`)

	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "[MGIT:MGIT-9.2] mine")
}
