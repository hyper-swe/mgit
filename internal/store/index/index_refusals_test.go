package index

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// failingEntropy is a randomness source that has run dry.
type failingEntropy struct{}

func (failingEntropy) Read([]byte) (int, error) { return 0, errors.New("entropy exhausted") }

// When no audit id can be made, the audit appenders return the error and
// write nothing; they never store a row under an empty or reused id.
// Refs: MGIT-9.7, FR-17.18
func TestAuditAppenders_RefuseWhenNoIdCanBeMade(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	s.ulidEntropy = ulid.Monotonic(failingEntropy{}, 0)

	id, err := s.newULID()
	require.ErrorContains(t, err, "new ulid")
	require.Empty(t, id)

	ev := testSandboxEvent()
	require.ErrorContains(t, s.AppendSandboxEvent(ctx, ev), "append sandbox event")
	events, err := s.ListSandboxEvents(ctx, ev.SandboxID)
	require.NoError(t, err)
	require.Empty(t, events)

	rec := testEgressRecord()
	require.ErrorContains(t, s.AppendEgressRecord(ctx, rec), "append egress record")
	egress, err := s.ListEgressBySandbox(ctx, rec.SandboxID)
	require.NoError(t, err)
	require.Empty(t, egress)
}

// unreadableResult is a write result whose row count cannot be read.
type unreadableResult struct{}

func (unreadableResult) LastInsertId() (int64, error) { return 0, nil }
func (unreadableResult) RowsAffected() (int64, error) { return 0, errors.New("row count lost") }

// A registry write whose row count cannot be read is an error, never taken as
// a write that found its sandbox. Refs: MGIT-9.7
func TestRequireOneRow_AnUnreadableRowCountIsAnError(t *testing.T) {
	err := requireOneRow(unreadableResult{}, "01SANDBOX97")
	require.ErrorContains(t, err, "rows affected")
	require.NotErrorIs(t, err, model.ErrSandboxNotFound)
}

// A stored lock expiry reads back as written; a column that does not parse is
// left at its zero value rather than failing the read. Refs: MGIT-9.7, FR-5
func TestGetBranch_ReadsTheStoredLockExpiry(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	taskID, err := model.ParseTaskID("MGIT-9.7")
	require.NoError(t, err)
	require.NoError(t, s.CreateBranch(ctx, &model.Branch{Name: "task/MGIT-9.7", TaskID: taskID, HeadCommit: "h97"}))
	until := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
	setLockedUntil := func(v string) {
		t.Helper()
		require.NoError(t, s.WriteTx(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "UPDATE branches SET locked_until = ? WHERE name = ?", v, "task/MGIT-9.7")
			return err
		}))
	}

	setLockedUntil(until.Format(time.RFC3339))
	b, err := s.GetBranch(ctx, "task/MGIT-9.7")
	require.NoError(t, err)
	require.True(t, until.Equal(b.LockedUntil), "locked_until: %v", b.LockedUntil)

	setLockedUntil("not-a-time")
	b, err = s.GetBranch(ctx, "task/MGIT-9.7")
	require.NoError(t, err)
	require.True(t, b.LockedUntil.IsZero(), "locked_until: %v", b.LockedUntil)
}

// An egress audit row whose timestamp does not parse is reported as index
// corruption, never rendered as year 1. Refs: MGIT-9.7, FR-17.18
func TestListEgress_AMalformedTimestampIsCorruption(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	require.NoError(t, s.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO sandbox_egress_log
			(id, sandbox_id, task_id, decision, protocol, created_at)
			VALUES ('01EGRESS97', '01SANDBOX97', 'MGIT-9.7', 'allow', 'tcp', 'not-a-time')`)
		return err
	}))

	recs, err := s.ListEgressBySandbox(ctx, "01SANDBOX97")
	require.ErrorIs(t, err, model.ErrIndexCorrupted)
	require.Nil(t, recs)
}

// DeriveState reports a sandbox_events table it cannot read as an error, not
// as a sandbox it has never seen. Refs: MGIT-9.7, FR-17.18
func TestDeriveState_AnUnreadableEventLogIsAnError(t *testing.T) {
	s := newTestStore(t)
	dropTable(t, s, "sandbox_events")

	state, err := s.DeriveState(context.Background(), "01SANDBOX97")
	require.ErrorContains(t, err, "derive state")
	require.NotErrorIs(t, err, model.ErrSandboxNotFound)
	require.Empty(t, state)
}

// A land commit made in a sandbox carries its sandbox id in the content
// snapshot, and marking it delivered a second time changes nothing.
// Refs: MGIT-9.7, MGIT-323, FR-17.18
func TestContentSnapshot_SandboxLandRow_DeliveredOnce(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	require.NoError(t, s.AppendTaskCommit(ctx, TaskCommitInsert{
		TaskID: "MGIT-9.7", CommitHash: "land97", ContentHash: "c97", Position: 0,
		SandboxID: "01SANDBOX97", Origin: OriginLand,
	}))

	snap, err := s.GetContentSnapshot(ctx, "MGIT-9.7")
	require.NoError(t, err)
	require.Len(t, snap, 1)
	require.NotNil(t, snap[0].SandboxID)
	require.Equal(t, "01SANDBOX97", *snap[0].SandboxID)
	require.Equal(t, OriginLand, snap[0].Origin)
	require.Equal(t, AdmissionPending, snap[0].State)

	require.NoError(t, s.RecordDelivered(ctx, []CommitRecord{snap[0].CommitRecord}))
	require.NoError(t, s.RecordDelivered(ctx, []CommitRecord{snap[0].CommitRecord}))

	snap, err = s.GetContentSnapshot(ctx, "MGIT-9.7")
	require.NoError(t, err)
	require.Len(t, snap, 1)
	require.Equal(t, AdmissionDelivered, snap[0].State)
	require.NoError(t, s.RequireContentCommit(ctx, "land97"))
}

// rawDatabase creates a database file holding only the given statements, as
// an older or damaged index would.
func rawDatabase(t *testing.T, stmts ...string) string {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "index.db")
	db, err := sql.Open(driverName, dbPath)
	require.NoError(t, err)
	for _, stmt := range stmts {
		_, err := db.Exec(stmt)
		require.NoError(t, err)
	}
	require.NoError(t, db.Close())
	return dbPath
}

// New refuses a database whose schema version cannot be read, and one whose
// new version cannot be recorded; it opens neither. Refs: MGIT-9.7
func TestNew_RefusesADatabaseWhoseVersionCannotBeKept(t *testing.T) {
	unreadable := rawDatabase(t, "CREATE TABLE schema_version (v INTEGER, applied_at TEXT)")
	s, err := New(unreadable, fixedClock())
	require.Nil(t, s)
	require.ErrorContains(t, err, "check schema version")

	frozen := rawDatabase(t,
		"CREATE TABLE schema_version (version INTEGER NOT NULL, applied_at TEXT NOT NULL)",
		"CREATE TRIGGER schema_version_frozen BEFORE INSERT ON schema_version BEGIN SELECT RAISE(ABORT, 'versions frozen'); END")
	s, err = New(frozen, fixedClock())
	require.Nil(t, s)
	require.ErrorContains(t, err, "insert schema version")
}
