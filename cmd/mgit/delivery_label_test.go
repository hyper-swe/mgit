package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hyper-swe/mgit/internal/store/index"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	pendingHash = "1111111111111111111111111111111111111111"
	legacyHash  = "2222222222222222222222222222222222222222"
)

// appendLedgerRows adds raw ledger rows beside the ones the CLI wrote, as a
// sandbox land that was not delivered, or an import with no origin, leaves them.
func appendLedgerRows(t *testing.T, dir string, rows ...index.TaskCommitInsert) {
	t.Helper()
	idx, err := index.New(filepath.Join(dir, ".mgit", "index.db"), time.Now)
	require.NoError(t, err)
	defer func() { require.NoError(t, idx.Close()) }()
	for _, row := range rows {
		require.NoError(t, idx.AppendTaskCommit(context.Background(), row))
	}
}

// labeledTask is a task with one delivered host commit, one pending land row
// and one row with no origin. It returns the repository and the host commit.
func labeledTask(t *testing.T) (dir, hostHash string) {
	t.Helper()
	dir = t.TempDir()
	t.Chdir(dir)
	require.NoError(t, runCLI(t, "init", "--no-agent-files"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o600))
	require.NoError(t, runCLI(t, "commit", "-a", "--task-id", "LBL-1", "-m", "host step"))
	out, _, err := runCLICap(t, "show", "--task-id", "LBL-1", "--json")
	require.NoError(t, err)
	var rows []index.CommitRecord
	require.NoError(t, json.Unmarshal([]byte(out), &rows))
	require.Len(t, rows, 1)
	appendLedgerRows(t, dir,
		index.TaskCommitInsert{TaskID: "LBL-1", CommitHash: pendingHash, ContentHash: "p", Position: 1, Origin: index.OriginLand},
		index.TaskCommitInsert{TaskID: "LBL-1", CommitHash: legacyHash, ContentHash: "l", Position: 2})
	return dir, rows[0].CommitHash
}

// deliveryByHash reads the delivery field of each ledger row in a JSON array.
func deliveryByHash(t *testing.T, data []byte) map[string]string {
	t.Helper()
	var rows []map[string]any
	require.NoError(t, json.Unmarshal(data, &rows), string(data))
	got := map[string]string{}
	for _, row := range rows {
		hash, _ := row["commit_hash"].(string)
		label, _ := row["delivery"].(string)
		got[hash] = label
	}
	return got
}

// Every task-ledger JSON the CLI prints says which rows reached the host.
// Refs: MGIT-323.6
func TestDeliveryLabel_TaskLedgerJSON(t *testing.T) {
	_, host := labeledTask(t)
	want := map[string]string{host: "delivered", pendingHash: "undelivered", legacyHash: "unknown"}

	shown, _, err := runCLICap(t, "show", "--task-id", "LBL-1", "--json")
	require.NoError(t, err)
	assert.Equal(t, want, deliveryByHash(t, []byte(shown)), "show --task-id")

	exported, _, err := runCLICap(t, "export", "--task-id", "LBL-1", "--format", "json")
	require.NoError(t, err)
	assert.Equal(t, want, deliveryByHash(t, []byte(exported)), "export --format json")

	logged, _, err := runCLICap(t, "log", "--task-id", "LBL-1", "--json")
	require.NoError(t, err)
	var trail struct {
		Commits json.RawMessage `json:"commits"`
	}
	require.NoError(t, json.Unmarshal([]byte(logged), &trail))
	assert.Equal(t, want, deliveryByHash(t, trail.Commits), "log --task-id")
}

// Text output marks the rows that were not delivered and leaves a delivered
// row as it was. Refs: MGIT-323.6
func TestDeliveryLabel_TaskLedgerTextMarksOnlyUndeliveredRows(t *testing.T) {
	_, host := labeledTask(t)
	for _, args := range [][]string{{"show", "--task-id", "LBL-1"}, {"log", "--task-id", "LBL-1"}} {
		out, _, err := runCLICap(t, args...)
		require.NoError(t, err)
		for hash, mark := range map[string]string{pendingHash: "[undelivered]", legacyHash: "[delivery unknown]"} {
			assert.Contains(t, lineWith(t, out, hash[:7]), mark, "%v", args)
		}
		for _, mark := range []string{"[undelivered]", "[delivery unknown]"} {
			assert.NotContains(t, lineWith(t, out, host[:7]), mark, "%v: a delivered row carries no mark", args)
		}
	}
}

func lineWith(t *testing.T, out, needle string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, needle) {
			return line
		}
	}
	t.Fatalf("no line with %s in:\n%s", needle, out)
	return ""
}

// `show <hash>` labels a commit the ledger knows. A commit with rows that
// disagree takes the least delivered one. A commit with no row gets no label.
// Refs: MGIT-323.6
func TestDeliveryLabel_ShowByHash(t *testing.T) {
	dir, host := labeledTask(t)

	text, _, err := runCLICap(t, "show", host)
	require.NoError(t, err)
	assert.Contains(t, text, "Delivery: delivered")
	out, _, err := runCLICap(t, "show", host, "--json")
	require.NoError(t, err)
	var shown map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &shown))
	assert.Equal(t, "delivered", shown["delivery"])

	appendLedgerRows(t, dir, index.TaskCommitInsert{TaskID: "LBL-2", CommitHash: host, ContentHash: "l"})
	text, _, err = runCLICap(t, "show", host)
	require.NoError(t, err)
	assert.Contains(t, text, "Delivery: unknown")
}

func TestDeliveryLabel_ShowOfACommitWithNoLedgerRowHasNone(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	require.NoError(t, runCLI(t, "init", "--no-agent-files"))
	head, _, err := runCLICap(t, "log", "--json")
	require.NoError(t, err)
	var commits []map[string]any
	require.NoError(t, json.Unmarshal([]byte(head), &commits), head)
	require.NotEmpty(t, commits)
	hash, _ := commits[len(commits)-1]["commit_id"].(string)
	require.NotEmpty(t, hash)

	text, _, err := runCLICap(t, "show", hash)
	require.NoError(t, err)
	assert.NotContains(t, text, "Delivery:")
	out, _, err := runCLICap(t, "show", hash, "--json")
	require.NoError(t, err)
	assert.NotContains(t, out, `"delivery"`)
}

// Verification checks integrity. It keeps passing, and it says how many rows
// were not delivered, so a pass is not read as delivery. Refs: MGIT-323.6
func TestDeliveryLabel_VerifyCountsRowsNotDelivered(t *testing.T) {
	dir, host := labeledTask(t)

	appendLedgerRows(t, dir, index.TaskCommitInsert{TaskID: "LBL-3", CommitHash: host, ContentHash: "l"})
	// verify prints through the command's writer, which comes back second
	_, out, err := runCLICap(t, "verify", "--task-id", "LBL-3")
	require.NoError(t, err)
	// the appended row carries no diffs, so it is not recomputed (MGIT-11.12.8)
	assert.Contains(t, out, "Task LBL-3: 0 verified, 1 not checked (diffs not stored)")
	assert.Contains(t, out, "1 of 1 ledger rows are not delivered")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "b.txt"), []byte("two\n"), 0o600))
	require.NoError(t, runCLI(t, "commit", "-a", "--task-id", "LBL-4", "-m", "clean step"))
	_, out, err = runCLICap(t, "verify", "--task-id", "LBL-4")
	require.NoError(t, err)
	require.Contains(t, out, "Task LBL-4: all commits verified")
	assert.NotContains(t, out, "not delivered")
}
