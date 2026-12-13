package http

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRESTSquash_InWorktreeForOtherTask_Conflict(t *testing.T) {
	srv, _ := setupWorktreeServer(t)

	rec := postJSON(t, srv, "/api/v1/squash", `{"task_id":"MGIT-9.1"}`)

	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "does not match worktree binding")
}
