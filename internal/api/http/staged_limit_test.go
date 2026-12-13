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

	gitstore "github.com/hyper-swe/mgit/internal/store/git"
	"github.com/hyper-swe/mgit/internal/store/index"
)

func postCommit(t *testing.T, srv *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/commits", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Echo().ServeHTTP(rec, req)
	return rec
}

// setupLimitedServer builds a REST server on a repository that configures a
// one-megabyte staging limit and holds a two-megabyte file.
func setupLimitedServer(t *testing.T) (*Server, *gitstore.Repository) {
	t.Helper()
	dir := t.TempDir()
	clock := fixedClock()
	repo, err := gitstore.Init(dir, clock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	require.NoError(t, os.WriteFile(filepath.Join(repo.MgitDir(), "config.json"),
		[]byte(`{"limits":{"max_staged_file_mb":1}}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "big.bin"), make([]byte, 2<<20), 0o600))
	idx, err := index.New(filepath.Join(repo.MgitDir(), "index.db"), clock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = idx.Close() })
	return NewServer(repo, idx, clock), repo
}

func TestRESTCommit_FileOverConfiguredLimit_ConflictAndNothingWritten(t *testing.T) {
	srv, repo := setupLimitedServer(t)
	before, err := repo.Head()
	require.NoError(t, err)

	rec := postCommit(t, srv, `{"task_id":"MGIT-9.1","message":"big","stage_all":true}`)

	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "limits.max_staged_file_mb")
	after, err := repo.Head()
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

func TestRESTCommit_FileOverConfiguredLimit_AllowLargeCommits(t *testing.T) {
	srv, _ := setupLimitedServer(t)

	rec := postCommit(t, srv,
		`{"task_id":"MGIT-9.1","message":"big","stage_all":true,"allow_large":true}`)

	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
}
