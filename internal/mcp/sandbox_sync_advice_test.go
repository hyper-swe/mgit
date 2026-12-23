package mcp

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/hyper-swe/mgit/internal/model"
)

// TestSyncErrorText_SaysWhereForceDoesNotHelp: some conflicts stay under force,
// and the general advice must not contradict their reasons.
func TestSyncErrorText_SaysWhereForceDoesNotHelp(t *testing.T) {
	report := &model.WorktreeSyncReport{Conflicts: []model.WorktreeSyncConflict{{Path: "draft.txt", Reason: "modified"}}}

	text := syncErrorText(errors.New("refused"), report)

	assert.Contains(t, text, "draft.txt (modified)")
	assert.Contains(t, text, "Force does not help for a path whose reason says so.")
}
