package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An import that names a formula this build does not know is refused whole,
// and the refusal names the record. Refs: ADR-002, MGIT-11.12.8
func TestBundleImport_UnknownContentHashVersion_RefusesAndNamesTheRecord(t *testing.T) {
	src := setupTestEnv(t)
	stageAndCommitFiles(t, src, "MGIT-42.1", "one", map[string]string{"f.txt": "one\n"})
	bad := stageAndCommitFiles(t, src, "MGIT-42.1", "two", map[string]string{"f.txt": "two\n"})
	data, err := NewBundleService(src.idx, fixedClock()).Export(context.Background(), []string{"MGIT-42.1"})
	require.NoError(t, err)

	var bundle Bundle
	require.NoError(t, json.Unmarshal(data, &bundle))
	require.Len(t, bundle.TaskCommits, 2)
	bundle.TaskCommits[1].ContentHashVersion = 7
	bundle.Manifest.ChecksumSHA256, err = canonicalChecksum(bundle.TaskCommits)
	require.NoError(t, err)
	data, err = json.Marshal(bundle)
	require.NoError(t, err)

	dst := setupTestEnv(t)
	_, err = NewBundleService(dst.idx, fixedClock()).Import(context.Background(), data, ImportMerge)

	require.ErrorContains(t, err, "unknown content_hash_version 7")
	assert.ErrorContains(t, err, bad.CommitID)
	rows, err := dst.idx.GetTaskCommits(context.Background(), "MGIT-42.1")
	require.NoError(t, err)
	assert.Empty(t, rows, "a refused bundle writes nothing")
}
