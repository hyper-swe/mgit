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
// when its table is gone; none reports success instead. The error must name
// the dropped table, so a refusal that needs no database does not pass.
// Refs: MGIT-9.7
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
			require.ErrorContains(t, c.call(context.Background(), s), "no such table: "+c.table)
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

// The store refuses malformed input before it touches the database, and an
// empty batch of task commits is a no-op. Refs: MGIT-9.7
func TestStoreWrites_RefuseMalformedInput(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	require.ErrorContains(t, s.UpsertSandbox(ctx, nil), "registration must not be nil")
	require.Error(t, s.UpsertSandbox(ctx, &model.SandboxRegistration{}))
	require.ErrorContains(t, s.SetSandboxState(ctx, "01SANDBOX97", "no-such-state"), "unknown state")
	require.Error(t, s.AppendSandboxEvent(ctx, &model.SandboxEvent{}))
	require.Error(t, s.AppendEgressRecord(ctx, &model.EgressRecord{}))

	require.NoError(t, s.AppendTaskCommits(ctx, nil))
	rows, err := s.GetTaskCommits(ctx, "MGIT-9.7")
	require.NoError(t, err)
	require.Empty(t, rows)
}

// The read-only registry reader reports a registry it cannot read, rather than
// an empty list of sandboxes. Refs: MGIT-9.7
func TestReadSandboxRegistrations_AMissingRegistryIsAnError(t *testing.T) {
	regs, err := ReadSandboxRegistrations(context.Background(), filepath.Join(t.TempDir(), "absent.db"))
	require.ErrorContains(t, err, "read sandbox registry schema")
	require.Nil(t, regs)
}

// A database whose content_admissions table was replaced by a view cannot take
// that table's index: New refuses it while creating the tables.
// Refs: MGIT-9.7, MGIT-323
func TestNew_RefusesADatabaseWhoseTablesCannotBeCreated(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "index.db")
	s, err := New(dbPath, fixedClock())
	require.NoError(t, err)
	ctx := context.Background()
	require.NoError(t, s.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DROP TABLE content_admissions"); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "CREATE VIEW content_admissions AS SELECT 1 AS id")
		return err
	}))
	require.NoError(t, s.Close())

	reopened, err := New(dbPath, fixedClock())
	require.Nil(t, reopened)
	require.ErrorContains(t, err, "create tables")
}
