package main

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// taskWithOneCommit returns a repository holding one commit under VH-1.
func taskWithOneCommit(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	require.NoError(t, runCLI(t, "init", "--no-agent-files"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o600))
	require.NoError(t, runCLI(t, "commit", "-a", "--task-id", "VH-1", "-m", "step"))
	return dir
}

// editLedger writes to the index behind mgit's back, as a tamperer would. It
// removes the no-update trigger first.
func editLedger(t *testing.T, dir string, statements ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, ".mgit", "index.db"))
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	_, err = db.Exec("DROP TRIGGER IF EXISTS task_commits_no_update")
	require.NoError(t, err)
	for _, s := range statements {
		_, err = db.Exec(s)
		require.NoError(t, err, s)
	}
}

// editStoredDiffs applies edit where the ledger stores hashed diffs. A ledger
// without those columns already holds no diffs, so the assertions that follow
// judge verify's behaviour there and not the setup.
func editStoredDiffs(t *testing.T, dir, edit string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, ".mgit", "index.db"))
	require.NoError(t, err)
	var columns int
	err = db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('task_commits') " +
		"WHERE name IN ('hashed_diffs', 'has_hashed_diffs')").Scan(&columns)
	require.NoError(t, db.Close())
	require.NoError(t, err)
	if columns == 2 {
		editLedger(t, dir, edit)
	}
}

// verifyOutput runs verify and returns everything it printed.
func verifyOutput(t *testing.T, args ...string) (string, error) {
	t.Helper()
	stdout, stderr, err := runCLICap(t, append([]string{"verify"}, args...)...)
	return stdout + stderr, err
}

var verifyForms = map[string][]string{"repository": nil, "task": {"--task-id", "VH-1"}}

// Refs: ADR-002, MGIT-11.12.8
func TestVerify_AlteredContentHash_Fails(t *testing.T) {
	dir := taskWithOneCommit(t)
	editLedger(t, dir, "UPDATE task_commits SET content_hash = '"+strings.Repeat("0", 64)+"'")

	for name, args := range verifyForms {
		t.Run(name, func(t *testing.T) {
			out, err := verifyOutput(t, args...)
			require.Error(t, err, out)
			assert.Contains(t, out+err.Error(), "content_hash mismatch")
		})
	}
}

// Refs: ADR-002, MGIT-11.12.8
func TestVerify_UnknownContentHashVersion_Fails(t *testing.T) {
	dir := taskWithOneCommit(t)
	editLedger(t, dir, "UPDATE task_commits SET content_hash_version = 7")

	for name, args := range verifyForms {
		t.Run(name, func(t *testing.T) {
			out, err := verifyOutput(t, args...)
			require.Error(t, err, out)
			assert.Contains(t, out+err.Error(), "unknown content_hash_version 7")
		})
	}
}

// A row from before diffs were stored is reported, and nothing says all clear.
// Refs: MGIT-11.12.8
func TestVerify_RowWithoutStoredDiffs_IsNotCheckedNeverAllClear(t *testing.T) {
	dir := taskWithOneCommit(t)
	editStoredDiffs(t, dir, "UPDATE task_commits SET has_hashed_diffs = 0, hashed_diffs = NULL")

	for name, args := range verifyForms {
		t.Run(name, func(t *testing.T) {
			out, err := verifyOutput(t, args...)
			require.NoError(t, err, out)
			assert.Contains(t, out, "0 verified, 1 not checked (diffs not stored)")
			assert.NotContains(t, out, "All checks passed")
			assert.NotContains(t, out, "all commits verified")

			out, err = verifyOutput(t, append([]string{"--json"}, args...)...)
			require.NoError(t, err, out)
			var report struct {
				Verified      int      `json:"verified"`
				NotChecked    int      `json:"not_checked"`
				NotCheckedIDs []string `json:"not_checked_ids"`
			}
			require.NoError(t, json.Unmarshal([]byte(out), &report), out)
			assert.Equal(t, 0, report.Verified)
			assert.Equal(t, 1, report.NotChecked)
			assert.Len(t, report.NotCheckedIDs, 1)
		})
	}
}

// A row written with its diffs cannot lose them and pass as an old row.
// Refs: MGIT-11.12.8
func TestVerify_StoredDiffsRemoved_Fails(t *testing.T) {
	dir := taskWithOneCommit(t)
	editStoredDiffs(t, dir, "UPDATE task_commits SET hashed_diffs = NULL")

	out, err := verifyOutput(t)
	require.Error(t, err, out)
	assert.Contains(t, out+err.Error(), "stored diffs are missing")
}
