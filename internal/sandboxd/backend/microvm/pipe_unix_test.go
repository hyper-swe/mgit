//go:build unix

package microvm

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/treefs"
)

// TestManager_APipeDoesNotHoldUpALanding: a pipe in the guest's tree holds up
// neither the sync nor the landing, which waits for the same lock.
func TestManager_APipeDoesNotHoldUpALanding(t *testing.T) {
	f := newSyncFixture(t, map[string]string{"a.txt": "OLD"})
	pipe := filepath.Join(f.staged, "pipe")
	require.NoError(t, syscall.Mkfifo(pipe, 0o600))
	writeFiles(t, f.worktree, map[string]string{"a.txt": "NEW"})

	done := make(chan [2]error, 1)
	go func() {
		_, syncErr := f.mgr.SyncWorktree(context.Background(), f.id, model.WorktreeSyncOptions{})
		landErr := f.mgr.WithSyncRecord(context.Background(), f.id, func(string) error { return nil })
		done <- [2]error{syncErr, landErr}
	}()

	select {
	case errs := <-done:
		require.NoError(t, errs[0])
		require.NoError(t, errs[1])
	case <-time.After(20 * time.Second):
		// Opening both ends lets a waiting open go; there may be several.
		for waiting := true; waiting; {
			if both, err := os.OpenFile(pipe, os.O_RDWR|syscall.O_NONBLOCK, 0); err == nil { //nolint:gosec // a t.TempDir path this test made
				_ = both.Close()
			}
			select {
			case <-done:
				waiting = false
			case <-time.After(50 * time.Millisecond):
			}
		}
		t.Fatal("a pipe held up the sync and the landing")
	}
}

// TestManager_AFailedSyncSaysWhetherItWrote: a listing that fails comes before
// any write, a delivery that fails does not.
func TestManager_AFailedSyncSaysWhetherItWrote(t *testing.T) {
	t.Run("folders_too_deep_to_list", func(t *testing.T) {
		f, log := recordingFixture(t)
		at, err := os.OpenRoot(f.staged)
		require.NoError(t, err)
		for range 1025 { // the path is too long for the system in one piece
			require.NoError(t, at.Mkdir("deep", 0o750))
			next, err := at.OpenRoot("deep")
			require.NoError(t, err)
			require.NoError(t, at.Close())
			at = next
		}
		require.NoError(t, at.Close())
		writeFiles(t, f.worktree, map[string]string{"pkg/app.go": "V2"})

		_, err = f.mgr.SyncWorktree(context.Background(), f.id, model.WorktreeSyncOptions{})

		require.ErrorIs(t, err, treefs.ErrTooDeep)
		require.ErrorContains(t, err, `"deep"`)
		require.Equal(t, "V1", readStaged(t, f, "pkg/app.go"))
		records := log.events(t, "sync_failed")
		require.Len(t, records, 1)
		require.Contains(t, records[0]["msg"], "nothing was written")
	})
	t.Run("a_folder_that_takes_no_file", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root may write into any folder")
		}
		f, log := recordingFixture(t)
		writeFiles(t, f.worktree, map[string]string{"pkg/new.go": "NEW"})
		pkg := filepath.Join(f.staged, "pkg")
		require.NoError(t, os.Chmod(pkg, 0o500))       //nolint:gosec // a folder needs its execute bit; the mode injects the fault
		t.Cleanup(func() { _ = os.Chmod(pkg, 0o750) }) //nolint:gosec // as above

		_, err := f.mgr.SyncWorktree(context.Background(), f.id, model.WorktreeSyncOptions{})

		require.Error(t, err)
		records := log.events(t, "sync_failed")
		require.Len(t, records, 1)
		require.Contains(t, records[0]["msg"], "may be partly updated")
	})
}
