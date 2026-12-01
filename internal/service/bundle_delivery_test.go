package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hyper-swe/mgit/internal/store/index"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func labeledBundle(t *testing.T) []byte {
	t.Helper()
	env := setupTestEnv(t)
	ctx := context.Background()
	for _, row := range []index.TaskCommitInsert{
		{TaskID: "LBL-1", CommitHash: "host", ContentHash: "h", Position: 0, Origin: index.OriginHost},
		{TaskID: "LBL-1", CommitHash: "pending", ContentHash: "p", Position: 1, Origin: index.OriginLand},
		{TaskID: "LBL-1", CommitHash: "legacy", ContentHash: "l", Position: 2},
	} {
		require.NoError(t, env.idx.AppendTaskCommit(ctx, row))
	}
	data, err := NewBundleService(env.idx, fixedClock()).Export(ctx, []string{"LBL-1"})
	require.NoError(t, err)
	return data
}

// requireImportedWithoutAuthority imports into an empty repository and checks
// that no row there counts as delivered, whatever the file says.
func requireImportedWithoutAuthority(t *testing.T, data []byte, rows int) {
	t.Helper()
	env := setupTestEnv(t)
	ctx := context.Background()
	result, err := NewBundleService(env.idx, fixedClock()).Import(ctx, data, ImportReplace)
	require.NoError(t, err)
	require.Equal(t, rows, result.Imported)
	snapshot, err := env.idx.GetContentSnapshot(ctx, "LBL-1")
	require.NoError(t, err)
	require.Len(t, snapshot, rows)
	for _, row := range snapshot {
		assert.Empty(t, row.Origin, row.CommitHash)
		assert.Empty(t, row.State, row.CommitHash)
	}
	_, err = env.idx.GetContentCommits(ctx, "LBL-1")
	require.ErrorContains(t, err, "ambiguous content eligibility")
}

// A version 2 bundle carries each row's delivery label, for the reader's
// information. Refs: MGIT-323.6
func TestBundleDelivery_VersionTwoCarriesLabelsThatGrantNothing(t *testing.T) {
	data := labeledBundle(t)
	var bundle struct {
		Version     string           `json:"version"`
		TaskCommits []map[string]any `json:"task_commits"`
	}
	require.NoError(t, json.Unmarshal(data, &bundle))
	assert.Equal(t, "2", bundle.Version)
	got := map[any]any{}
	for _, row := range bundle.TaskCommits {
		got[row["commit_hash"]] = row["delivery"]
	}
	assert.Equal(t, map[any]any{"host": "delivered", "pending": "undelivered", "legacy": "unknown"}, got)

	requireImportedWithoutAuthority(t, data, 3)
}

// The manifest checksum covers the labels. Refs: MGIT-323.6
func TestBundleDelivery_AChangedLabelFailsTheChecksum(t *testing.T) {
	data := labeledBundle(t)
	changed := strings.Replace(string(data), `"delivery": "undelivered"`, `"delivery": "delivered"`, 1)
	require.NotEqual(t, string(data), changed)

	_, err := NewBundleService(setupTestEnv(t).idx, fixedClock()).Import(context.Background(), []byte(changed), ImportMerge)

	require.ErrorContains(t, err, "checksum mismatch")
}

// A version 1 bundle, written before the labels, still imports. Its checksum is
// over the rows as that version wrote them. Refs: MGIT-323.6
func TestBundleDelivery_VersionOneStillImports(t *testing.T) {
	records := []index.CommitRecord{{
		ID: 1, TaskID: "LBL-1", CommitHash: "old", ContentHash: "o",
		AgentID: "a", Position: 0, CreatedAt: "2026-01-01T00:00:00Z",
	}}
	canonical, err := json.Marshal(records)
	require.NoError(t, err)
	sum := sha256.Sum256(canonical)
	data, err := json.Marshal(map[string]any{
		"version": "1", "format": BundleFormat, "created_at": "2026-01-01T00:00:00Z",
		"manifest":     BundleManifest{ChecksumSHA256: hex.EncodeToString(sum[:]), CommitCount: 1},
		"task_commits": records,
	})
	require.NoError(t, err)

	requireImportedWithoutAuthority(t, data, 1)
}

func TestBundleDelivery_ALaterVersionIsRefused(t *testing.T) {
	data := []byte(strings.Replace(string(labeledBundle(t)), `"version": "2"`, `"version": "3"`, 1))

	_, err := NewBundleService(setupTestEnv(t).idx, fixedClock()).Import(context.Background(), data, ImportMerge)

	require.ErrorContains(t, err, `unsupported version "3"`)
}
