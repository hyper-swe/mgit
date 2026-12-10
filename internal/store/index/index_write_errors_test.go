package index

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// Every store write, and the schema-version read, returns the database's error
// when its table is gone; none reports success instead. Refs: MGIT-9.7
func TestStoreWrites_ReturnTheErrorWhenTheirTableIsGone(t *testing.T) {
	cases := []struct {
		name  string
		table string
		call  func(context.Context, *Store) error
	}{
		{"SchemaVersion", "schema_version", func(ctx context.Context, s *Store) error { _, err := s.SchemaVersion(ctx); return err }},
		{"AppendEgressRecord", "sandbox_egress_log", func(ctx context.Context, s *Store) error { return s.AppendEgressRecord(ctx, testEgressRecord()) }},
		{"AppendSandboxEvent", "sandbox_events", func(ctx context.Context, s *Store) error { return s.AppendSandboxEvent(ctx, testSandboxEvent()) }},
		{"UpsertSandbox", "sandboxes", func(ctx context.Context, s *Store) error {
			return s.UpsertSandbox(ctx, testRegistration("01SANDBOX97", "MGIT-9.7", "/tmp/wt97"))
		}},
		{"AppendTaskCommits", "task_commits", func(ctx context.Context, s *Store) error {
			return s.AppendTaskCommits(ctx, []TaskCommitInsert{{TaskID: "MGIT-9.7", CommitHash: "h", Origin: OriginHost}})
		}},
		{"RecordDelivered", "task_commits", func(ctx context.Context, s *Store) error {
			return s.RecordDelivered(ctx, []CommitRecord{{TaskID: "MGIT-9.7", CommitHash: "h"}})
		}},
		{"InsertWorktree", "worktrees", func(ctx context.Context, s *Store) error {
			return s.InsertWorktree(ctx, &model.WorktreeInfo{Path: "/tmp/wt97", Branch: "task/MGIT-9.7", TaskID: "MGIT-9.7", AgentID: "a"})
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newTestStore(t)
			dropTable(t, s, c.table)
			require.Error(t, c.call(context.Background(), s))
		})
	}
}

// A worktree bound to a task comes back whole from GetWorktreeByTask: its path,
// branch, agent, pinned fork base, creation time and derived name.
// Refs: MGIT-9.7, MGIT-35
func TestGetWorktreeByTask_ReturnsTheBoundWorktree(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	require.NoError(t, s.InsertWorktree(ctx, &model.WorktreeInfo{
		Path: "/tmp/worktrees/agent-97", Branch: "task/MGIT-9.7", TaskID: "MGIT-9.7",
		AgentID: "agent-97", ForkBase: "base97",
	}))

	wt, err := s.GetWorktreeByTask(ctx, "MGIT-9.7")
	require.NoError(t, err)
	require.Equal(t, "/tmp/worktrees/agent-97", wt.Path)
	require.Equal(t, "task/MGIT-9.7", wt.Branch)
	require.Equal(t, "MGIT-9.7", wt.TaskID)
	require.Equal(t, "agent-97", wt.AgentID)
	require.Equal(t, "base97", wt.ForkBase)
	require.True(t, fixedClock()().Equal(wt.CreatedAt), "created_at: %v", wt.CreatedAt)
	require.Equal(t, "agent-97", wt.Name)
}

// A database whose worktrees table was replaced by a view cannot take the
// fork_base column: New refuses it with the migration error and leaves no
// half-open store. Refs: MGIT-9.7, MGIT-35
func TestNew_RefusesADatabaseItCannotMigrate(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "index.db")
	s, err := New(dbPath, fixedClock())
	require.NoError(t, err)
	ctx := context.Background()
	require.NoError(t, s.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DROP TABLE worktrees"); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "CREATE VIEW worktrees AS SELECT 1 AS path")
		return err
	}))
	require.NoError(t, s.Close())

	reopened, err := New(dbPath, fixedClock())
	require.Error(t, err)
	require.Nil(t, reopened)
	require.ErrorContains(t, err, "migrate")
	require.ErrorContains(t, err, "add column worktrees.fork_base")
}

// A host row is written already delivered, so marking it delivered changes
// nothing; a legacy row of unknown origin is refused as ambiguous, never given
// an origin by inference. Refs: MGIT-9.7, MGIT-323
func TestRecordDelivered_SkipsHostRowsAndRefusesLegacyRows(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	require.NoError(t, s.AppendTaskCommits(ctx, []TaskCommitInsert{{TaskID: "MGIT-9.7", CommitHash: "host97", ContentHash: "c97", Position: 0, Origin: OriginHost}}))
	require.NoError(t, s.AppendTaskCommit(ctx, TaskCommitInsert{TaskID: "MGIT-9.7", CommitHash: "legacy97", Position: 1}))
	rows, err := s.GetTaskCommits(ctx, "MGIT-9.7")
	require.NoError(t, err)
	require.Len(t, rows, 2)

	require.NoError(t, s.RecordDelivered(ctx, []CommitRecord{rows[0]}))
	require.NoError(t, s.RequireContentCommit(ctx, "host97"))
	require.ErrorContains(t, s.RecordDelivered(ctx, []CommitRecord{rows[1]}), "ambiguous content eligibility")
}
