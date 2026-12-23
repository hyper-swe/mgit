package microvm

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// recordLog keeps the manager's log lines for a test to read.
type recordLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *recordLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// events returns the log records whose event is name.
func (l *recordLog) events(t *testing.T, name string) []map[string]any {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []map[string]any
	for _, line := range bytes.Split(bytes.TrimSpace(l.buf.Bytes()), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		rec := map[string]any{}
		require.NoError(t, json.Unmarshal(line, &rec))
		if rec["event"] == name {
			out = append(out, rec)
		}
	}
	return out
}

func recordingFixture(t *testing.T) (syncFixture, *recordLog) {
	t.Helper()
	f := newSyncFixture(t, map[string]string{"pkg/app.go": "V1"})
	log := &recordLog{}
	f.mgr.cfg.Logger = slog.New(slog.NewJSONHandler(log, nil))
	return f, log
}

// TestManager_ARefusedSyncLeavesARecord: a refusal names the sandbox, the task
// and the paths in the log, for the verb and for the sync before a command.
func TestManager_ARefusedSyncLeavesARecord(t *testing.T) {
	states := map[string]func(t *testing.T, f syncFixture){
		"guest_edit": func(t *testing.T, f syncFixture) {
			writeFiles(t, f.staged, map[string]string{"pkg/app.go": "GUEST"})
		},
		"folder_is_now_a_link": func(t *testing.T, f syncFixture) {
			require.NoError(t, os.Rename(filepath.Join(f.staged, "pkg"), filepath.Join(f.staged, "moved")))
			require.NoError(t, os.Symlink("moved", filepath.Join(f.staged, "pkg")))
		},
	}
	runs := map[string]func(f syncFixture) error{
		"sync": func(f syncFixture) error {
			_, err := f.mgr.SyncWorktree(context.Background(), f.id, model.WorktreeSyncOptions{})
			return err
		},
		"before_a_command": func(f syncFixture) error {
			f.mgr.mu.Lock()
			sb := f.mgr.sandboxes[f.id]
			f.mgr.mu.Unlock()
			return f.mgr.syncBeforeExec(context.Background(), sb)
		},
	}
	for state, arrange := range states {
		for run, do := range runs {
			t.Run(state+"/"+run, func(t *testing.T) {
				f, log := recordingFixture(t)
				arrange(t, f)
				writeFiles(t, f.worktree, map[string]string{"pkg/app.go": "V2"})

				err := do(f)

				assert.ErrorIs(t, err, model.ErrWorktreeSyncConflict)
				records := log.events(t, "sync_refused")
				require.Len(t, records, 1, "a refused sync must leave one record")
				assert.Equal(t, f.id, records[0]["sandbox_id"])
				assert.Equal(t, "MGIT-76", records[0]["task_id"])
				assert.Contains(t, records[0]["error"], "pkg/app.go")
			})
		}
	}
}

// TestManager_ADryRunLeavesNoRefusalRecord: a query refused nothing.
func TestManager_ADryRunLeavesNoRefusalRecord(t *testing.T) {
	f, log := recordingFixture(t)
	writeFiles(t, f.staged, map[string]string{"pkg/app.go": "GUEST"})
	writeFiles(t, f.worktree, map[string]string{"pkg/app.go": "V2"})

	res, err := f.mgr.SyncWorktree(context.Background(), f.id, model.WorktreeSyncOptions{DryRun: true})

	require.NoError(t, err)
	assert.True(t, res.Refused)
	assert.Empty(t, log.events(t, "sync_refused"))
}
