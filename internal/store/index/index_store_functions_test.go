package index

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// DeleteBranch removes the row and is idempotent: a second delete, or a delete
// of a name that never had a row, is not an error. Refs: MGIT-9.7, MGIT-42
func TestDeleteBranch_RemovesTheRowAndIsIdempotent(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	gone, err := model.ParseTaskID("MGIT-9.7")
	require.NoError(t, err)
	other, err := model.ParseTaskID("MGIT-9.8")
	require.NoError(t, err)
	require.NoError(t, s.CreateBranch(ctx, &model.Branch{Name: "task/MGIT-9.7", TaskID: gone, HeadCommit: "h1"}))
	require.NoError(t, s.CreateBranch(ctx, &model.Branch{Name: "keep", TaskID: other, HeadCommit: "h2"}))

	require.NoError(t, s.DeleteBranch(ctx, "task/MGIT-9.7"))
	_, err = s.GetBranch(ctx, "task/MGIT-9.7")
	require.ErrorIs(t, err, model.ErrBranchNotFound)
	kept, err := s.GetBranch(ctx, "keep")
	require.NoError(t, err, "deleting one branch must not touch another")
	require.Equal(t, "h2", kept.HeadCommit)

	require.NoError(t, s.DeleteBranch(ctx, "task/MGIT-9.7"), "second delete is not an error")
	require.NoError(t, s.DeleteBranch(ctx, "never-existed"))
}

// LandAdmissions splits land rows by delivery; a commit with any undelivered
// land row is undelivered only, and host rows appear in neither set.
// Refs: MGIT-9.7, MGIT-323.5
func TestLandAdmissions_SplitsLandRowsByDelivery(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	und, del, err := s.LandAdmissions(ctx)
	require.NoError(t, err)
	require.Empty(t, und)
	require.Empty(t, del)

	require.NoError(t, s.AddCommitToTask(ctx, "MGIT-9.7", "host", "host-content", "agent", 0))
	require.NoError(t, s.AppendTaskCommits(ctx, []TaskCommitInsert{
		{TaskID: "MGIT-9.7", CommitHash: "landed", ContentHash: "c1", Origin: OriginLand, GuestContentHash: "g1", Position: 1},
		{TaskID: "MGIT-9.7", CommitHash: "pending", ContentHash: "c2", Origin: OriginLand, GuestContentHash: "g2", Position: 2},
	}))
	raw, err := s.GetTaskCommits(ctx, "MGIT-9.7")
	require.NoError(t, err)
	var landed CommitRecord
	for _, r := range raw {
		if r.CommitHash == "landed" {
			landed = r
		}
	}
	require.Equal(t, "landed", landed.CommitHash)
	require.NoError(t, s.RecordDelivered(ctx, []CommitRecord{landed}))

	und, del, err = s.LandAdmissions(ctx)
	require.NoError(t, err)
	require.Equal(t, map[string]struct{}{"pending": {}}, und)
	require.Equal(t, map[string]struct{}{"landed": {}}, del)

	// The same commit landed again, undelivered: it leaves the delivered set.
	require.NoError(t, s.AppendTaskCommits(ctx, []TaskCommitInsert{
		{TaskID: "MGIT-9.7b", CommitHash: "landed", ContentHash: "c1", Origin: OriginLand, GuestContentHash: "g1", Position: 0},
	}))
	und, del, err = s.LandAdmissions(ctx)
	require.NoError(t, err)
	require.Contains(t, und, "landed")
	require.NotContains(t, del, "landed")
	require.NotContains(t, und, "host")
	require.NotContains(t, del, "host")
}

// ReadSandboxRegistrations reads a live registry without writing to it, and
// refuses a missing file or a registry at another schema version.
// Refs: MGIT-9.7, MGIT-286
func TestReadSandboxRegistrations_ReadsAndRefuses(t *testing.T) {
	s, ctx := newSandboxRegistryStore(t)
	want := testRegistration("01SANDBOX97", "MGIT-9.7", "/tmp/wt97")
	require.NoError(t, s.UpsertSandbox(ctx, want))

	got, err := ReadSandboxRegistrations(ctx, s.Path())
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, want.Info.ID, got[0].Info.ID)
	require.Equal(t, want.Info.TaskID, got[0].Info.TaskID)

	_, err = ReadSandboxRegistrations(ctx, filepath.Join(t.TempDir(), "absent.db"))
	require.Error(t, err, "a missing registry is unknown, never empty")

	require.NoError(t, s.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO schema_version (version, applied_at) VALUES (?, ?)", schemaVersion+1, "2026-12-10T00:00:00Z")
		return err
	}))
	_, err = ReadSandboxRegistrations(ctx, s.Path())
	require.ErrorContains(t, err, "unsupported sandbox registry schema")
}

// Now reads the injected clock. Refs: MGIT-9.7
func TestStore_NowReadsTheInjectedClock(t *testing.T) {
	s := newTestStore(t)
	require.Equal(t, fixedClock()(), s.Now())
}
