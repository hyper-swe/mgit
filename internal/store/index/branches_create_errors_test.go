package index

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// Only a taken name is "branch already exists". Any other insert failure keeps
// its own cause, so the service does not treat it as a stale row. Refs: MGIT-43
func TestStore_CreateBranch_ADatabaseErrorIsNotABranchAlreadyExists(t *testing.T) {
	s := newTestStore(t)
	dropTable(t, s, "branches")

	err := s.CreateBranch(context.Background(), &model.Branch{Name: "task/MGIT-43", HeadCommit: "h1"})

	require.Error(t, err)
	assert.NotErrorIs(t, err, model.ErrBranchAlreadyExists)
	assert.ErrorContains(t, err, "no such table: branches")
}
