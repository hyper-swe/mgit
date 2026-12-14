package model

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func hashedCommit(t *testing.T, version int) Commit {
	t.Helper()
	tid, err := ParseTaskID("MGIT-1.2")
	require.NoError(t, err)
	return Commit{
		Message:            "[MGIT:MGIT-1.2] legacy",
		TaskID:             tid,
		ParentID:           strings.Repeat("a", 40),
		CreatedAt:          time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		AgentID:            "agent-1",
		ContentHashVersion: version,
	}
}

// A record written before versions existed still recomputes to the same value.
// The expected digest was computed outside this code from the original formula.
// Refs: ADR-002, MGIT-11.12.5
func TestComputeContentHash_LegacyVersion_MatchesOriginalFormula(t *testing.T) {
	c := hashedCommit(t, ContentHashLegacy)
	assert.Equal(t, "96ff124945737cf28d912a177ce09dbc3ab7836a657c94a6bb5050ebd643dd00", c.ComputeContentHash())
}

// Version 2 is pinned the same way: the tag, then each field after its 8-byte
// big-endian length, in this order. A change to the encoding changes every new
// record's value, so it needs a new version. Refs: ADR-002, MGIT-11.12.9
func TestComputeContentHash_V2_MatchesPinnedDigest(t *testing.T) {
	c := hashedCommit(t, ContentHashV2)
	assert.Equal(t, "7286984d0822929cc13c5763c7372896227e0243a3d4f45c999d558722ec701e", c.ComputeContentHash())
}

func TestComputeContentHash_V2_AgentIDChangesHash(t *testing.T) {
	a, b := hashedCommit(t, ContentHashV2), hashedCommit(t, ContentHashV2)
	b.AgentID = "agent-2"
	assert.NotEqual(t, a.ComputeContentHash(), b.ComputeContentHash())
}

// Moving bytes across the task_id/parent boundary must change the hash.
func TestComputeContentHash_V2_FieldBoundaryShiftChangesHash(t *testing.T) {
	a, b := hashedCommit(t, ContentHashV2), hashedCommit(t, ContentHashV2)
	long, err := ParseTaskID("MGIT-1.21")
	require.NoError(t, err)
	a.ParentID = "1abc"
	b.TaskID, b.ParentID = long, "abc"
	assert.NotEqual(t, a.ComputeContentHash(), b.ComputeContentHash())
}

// An unknown formula must never match a claimed digest.
func TestComputeContentHash_UnknownVersion_ReturnsEmpty(t *testing.T) {
	c := hashedCommit(t, 99)
	assert.Empty(t, c.ComputeContentHash())
}
