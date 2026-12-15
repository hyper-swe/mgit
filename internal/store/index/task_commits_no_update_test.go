package index

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// task_commits is append-only: the database itself refuses a change.
// Refs: FR-12, MGIT-11.12.8
func TestTaskCommits_UpdateIsRefused(t *testing.T) {
	s := newTestStore(t)
	require.NoError(t, s.AppendTaskCommit(context.Background(), TaskCommitInsert{
		TaskID: "MGIT-43", CommitHash: "h1", ContentHash: "c1", AgentID: "a",
	}))

	_, err := s.writeDB.ExecContext(context.Background(), "UPDATE task_commits SET content_hash = 'x'")

	assert.ErrorContains(t, err, "task_commits is append-only")
}
