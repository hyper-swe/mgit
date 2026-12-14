package index

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// dropTable removes one table from a live store, so the next read or write of
// that table fails inside its transaction. Refs: MGIT-9.7
func dropTable(t *testing.T, s *Store, table string) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, s.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DROP TABLE "+table)
		return err
	}))
}

// Every store method returns the database's error when its table cannot be
// read or written; none reports an empty answer or a success instead. The
// error must name the dropped table: a not-found or a refusal of a missing row
// would pass on an empty store with every table present.
// Refs: MGIT-9.7
func TestStoreMethods_ReturnTheErrorWhenTheirTableIsGone(t *testing.T) {
	cases := []struct {
		name  string
		table string
		call  func(context.Context, *Store) error
	}{
		{"ListWorktrees", "worktrees", func(ctx context.Context, s *Store) error { _, err := s.ListWorktrees(ctx); return err }},
		{"GetWorktreeByTask", "worktrees", func(ctx context.Context, s *Store) error { _, err := s.GetWorktreeByTask(ctx, "MGIT-9.7"); return err }},
		{"DeleteWorktree", "worktrees", func(ctx context.Context, s *Store) error { return s.DeleteWorktree(ctx, "/tmp/wt97") }},
		{"ListSandboxes", "sandboxes", func(ctx context.Context, s *Store) error { _, err := s.ListSandboxes(ctx); return err }},
		{"SetSandboxState", "sandboxes", func(ctx context.Context, s *Store) error {
			return s.SetSandboxState(ctx, "01SANDBOX97", model.StateSuspended)
		}},
		{"DeleteSandbox", "sandboxes", func(ctx context.Context, s *Store) error { return s.DeleteSandbox(ctx, "01SANDBOX97") }},
		{"ListSandboxEvents", "sandbox_events", func(ctx context.Context, s *Store) error {
			_, err := s.ListSandboxEvents(ctx, "01SANDBOX97")
			return err
		}},
		{"ListEgressBySandbox", "sandbox_egress_log", func(ctx context.Context, s *Store) error {
			_, err := s.ListEgressBySandbox(ctx, "01SANDBOX97")
			return err
		}},
		{"ListEgressByTask", "sandbox_egress_log", func(ctx context.Context, s *Store) error { _, err := s.ListEgressByTask(ctx, "MGIT-9.7"); return err }},
		{"ListBranches", "branches", func(ctx context.Context, s *Store) error { _, err := s.ListBranches(ctx); return err }},
		{"DeleteBranch", "branches", func(ctx context.Context, s *Store) error { return s.DeleteBranch(ctx, "task/MGIT-9.7") }},
		{"UpdateBranchHead", "branches", func(ctx context.Context, s *Store) error { return s.UpdateBranchHead(ctx, "task/MGIT-9.7", "h") }},
		{"GetTaskCommits", "task_commits", func(ctx context.Context, s *Store) error { _, err := s.GetTaskCommits(ctx, "MGIT-9.7"); return err }},
		{"GetCommitProvenance", "task_commits", func(ctx context.Context, s *Store) error { _, _, _, err := s.GetCommitProvenance(ctx, "h"); return err }},
		{"GetLabeledTaskCommits", "content_admissions", func(ctx context.Context, s *Store) error {
			_, err := s.GetLabeledTaskCommits(ctx, "MGIT-9.7")
			return err
		}},
		{"GetContentCommits", "content_admissions", func(ctx context.Context, s *Store) error { _, err := s.GetContentCommits(ctx, "MGIT-9.7"); return err }},
		{"RequireContentCommit", "content_admissions", func(ctx context.Context, s *Store) error { return s.RequireContentCommit(ctx, "h") }},
		{"LandAdmissions", "content_admissions", func(ctx context.Context, s *Store) error { _, _, err := s.LandAdmissions(ctx); return err }},
		{"CommitDelivery", "content_admissions", func(ctx context.Context, s *Store) error { _, err := s.CommitDelivery(ctx, "h"); return err }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newTestStore(t)
			dropTable(t, s, c.table)
			require.ErrorContains(t, c.call(context.Background(), s), "no such table: "+c.table)
		})
	}
}

// A task with no bound worktree answers ErrWorktreeNotFound, not a query error.
// Refs: MGIT-9.7, MGIT-35
func TestGetWorktreeByTask_NoWorktreeIsNotFound(t *testing.T) {
	s := newTestStore(t)
	_, err := s.GetWorktreeByTask(context.Background(), "MGIT-9.7")
	require.ErrorIs(t, err, model.ErrWorktreeNotFound)
}

// Each ledger row comes back with its label, in position order. Refs: MGIT-9.7, MGIT-323.6
func TestGetLabeledTaskCommits_LabelsEveryRow(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	require.NoError(t, s.AddCommitToTask(ctx, "MGIT-9.7", "h0", "c0", "agent", 0))
	require.NoError(t, s.AppendTaskCommits(ctx, []TaskCommitInsert{
		{TaskID: "MGIT-9.7", CommitHash: "h1", ContentHash: "c1", Origin: OriginLand, GuestContentHash: "g1", Position: 1},
	}))
	got, err := s.GetLabeledTaskCommits(ctx, "MGIT-9.7")
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, "h0", got[0].CommitHash)
	require.Equal(t, "h1", got[1].CommitHash)
	for _, r := range got {
		require.NotEmpty(t, r.Delivery, "row %s has no label", r.CommitHash)
	}
	require.NotEqual(t, got[0].Delivery, got[1].Delivery, "a host row and an undelivered land row carry different labels")
}
