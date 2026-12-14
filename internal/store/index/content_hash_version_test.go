package index

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// The formula version is stored with each row; a row appended without one
// (an earlier mgit, or a copied legacy record) reads back as legacy.
// Refs: ADR-002, MGIT-11.12.5
func TestAppendTaskCommit_ContentHashVersion_RoundTrips(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	require.NoError(t, store.AppendTaskCommit(ctx, TaskCommitInsert{
		TaskID: "MGIT-1", CommitHash: "aaa", ContentHash: "h1", Position: 0,
	}))
	require.NoError(t, store.AppendTaskCommit(ctx, TaskCommitInsert{
		TaskID: "MGIT-1", CommitHash: "bbb", ContentHash: "h2", Position: 1,
		ContentHashVersion: model.ContentHashV2,
	}))

	rows, err := store.GetTaskCommits(ctx, "MGIT-1")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, model.ContentHashLegacy, rows[0].ContentHashVersion)
	assert.Equal(t, model.ContentHashV2, rows[1].ContentHashVersion)
}
