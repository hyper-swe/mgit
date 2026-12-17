package microvm

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// Even when a host edit passes through, a separate uncommitted guest
// file must remain visible to the caller, including on a subsequent no-op.
func TestSyncMixedReportsGuestOnly(t *testing.T) {
	f := newSyncFixture(t, map[string]string{"tracked.txt": "base"})
	writeFiles(t, f.worktree, map[string]string{"made.txt": "kept"})
	writeFiles(t, f.staged, map[string]string{"shellmade.txt": "kept"})
	for i := 0; i < 2; i++ {
		report, err := f.mgr.SyncWorktree(context.Background(), f.id, model.WorktreeSyncOptions{})
		require.NoError(t, err)
		require.Equal(t, "kept", readStaged(t, f, "made.txt"))
		require.Equal(t, "kept", readStaged(t, f, "shellmade.txt"))
		_, err = os.Stat(filepath.Join(f.worktree, "shellmade.txt"))
		require.ErrorIs(t, err, os.ErrNotExist)
		raw, err := json.Marshal(report)
		require.NoError(t, err)
		var out struct {
			GuestOnly []string `json:"guest_only"`
		}
		require.NoError(t, json.Unmarshal(raw, &out))
		require.Equal(t, []string{"shellmade.txt"}, out.GuestOnly)
	}
}

func TestSyncDryRunReportsKeptGuestChanges(t *testing.T) {
	f := newSyncFixture(t, map[string]string{"tracked.txt": "base", "both": "base"})
	writeFiles(t, f.staged, map[string]string{"tracked.txt": "draft", "shellmade.txt": "kept", "both": "same"})
	writeFiles(t, f.worktree, map[string]string{"both": "same", "made.txt": "host"})
	report, err := f.mgr.SyncWorktree(context.Background(), f.id, model.WorktreeSyncOptions{DryRun: true})
	require.NoError(t, err)
	raw, err := json.Marshal(report.Bound(1))
	require.NoError(t, err)
	var out struct {
		GuestOnly []string `json:"guest_only"`
		Total     int      `json:"guest_only_total"`
		Truncated bool     `json:"truncated"`
	}
	require.NoError(t, json.Unmarshal(raw, &out))
	require.Equal(t, []string{"shellmade.txt"}, out.GuestOnly)
	require.Equal(t, 2, out.Total)
	require.True(t, out.Truncated)
	require.NoFileExists(t, filepath.Join(f.staged, "made.txt"))
	require.Equal(t, "draft", readStaged(t, f, "tracked.txt"))
}

func TestLandingSharesSyncLock(t *testing.T) {
	f := newSyncFixture(t, map[string]string{"a": "original"})
	sb := f.mgr.sandboxes[f.id]
	called := false
	err := f.mgr.WithSyncRecord(context.Background(), f.id, func(dir string) error {
		called = true
		require.Equal(t, filepath.Dir(f.staged), dir)
		if sb.syncMu.TryLock() {
			sb.syncMu.Unlock()
			t.Fatal("publication did not hold sync lock")
		}
		return nil
	})
	require.NoError(t, err)
	require.True(t, called)
	require.True(t, sb.syncMu.TryLock())
	sb.syncMu.Unlock()
}
