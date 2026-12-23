package microvm

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/sandboxd/worktreesync"
)

func beforeCommand(f syncFixture) error {
	f.mgr.mu.Lock()
	sb := f.mgr.sandboxes[f.id]
	f.mgr.mu.Unlock()
	return f.mgr.syncBeforeExec(context.Background(), sb)
}

// TestManager_UndoingTheHostEditLetsACommandRun is the way out the refusal
// names, at the step every command passes.
func TestManager_UndoingTheHostEditLetsACommandRun(t *testing.T) {
	f := newSyncFixture(t, map[string]string{"pkg/app.go": "V1"})
	require.NoError(t, os.Rename(filepath.Join(f.staged, "pkg"), filepath.Join(f.staged, "moved")))
	require.NoError(t, os.Symlink("moved", filepath.Join(f.staged, "pkg")))
	writeFiles(t, f.worktree, map[string]string{"pkg/app.go": "V2"})
	require.ErrorIs(t, beforeCommand(f), model.ErrWorktreeSyncConflict)

	writeFiles(t, f.worktree, map[string]string{"pkg/app.go": "V1"})

	require.NoError(t, beforeCommand(f))
}

// TestManager_TheRecordMovesWithTheHostWrite: the record states what is in the
// shared tree, so it moves also when the guest reads something else, or cannot
// be asked. The first is an error, the second a success that says so.
func TestManager_TheRecordMovesWithTheHostWrite(t *testing.T) {
	rows := map[string]struct {
		settler guestSettler
		check   func(t *testing.T, report *model.WorktreeSyncReport, err error)
	}{
		"the_guest_reads_other_content": {&fakeSettler{never: true}, func(t *testing.T, _ *model.WorktreeSyncReport, err error) {
			require.ErrorIs(t, err, ErrGuestViewNotSettled)
		}},
		"the_guest_cannot_be_asked": {noExecSettler{}, func(t *testing.T, report *model.WorktreeSyncReport, err error) {
			require.NoError(t, err)
			assert.Contains(t, report.Detail, "not verified")
		}},
	}
	for name, row := range rows {
		t.Run(name, func(t *testing.T) {
			f := newSyncFixture(t, map[string]string{"app.go": "V1"})
			f.mgr.settler = row.settler
			f.mgr.settleBudget = 30 * 1e6
			writeFiles(t, f.worktree, map[string]string{"app.go": "V2"})

			report, err := f.mgr.SyncWorktree(context.Background(), f.id, model.WorktreeSyncOptions{})

			row.check(t, report, err)
			record, err := worktreesync.LoadManifest(filepath.Dir(f.staged))
			require.NoError(t, err)
			want, err := worktreesync.BuildManifest(f.staged)
			require.NoError(t, err)
			assert.Equal(t, "V2", readStaged(t, f, "app.go"))
			assert.Equal(t, want, record)
		})
	}
}
