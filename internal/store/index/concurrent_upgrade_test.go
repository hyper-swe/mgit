package index

import (
	"database/sql"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Several processes can be the first to open an older index after an upgrade.
// Each may find a column missing and try to add it; all must open.
// Refs: MGIT-11.12.8
func TestNew_ConcurrentOpensOfOlderIndex_AllSucceed(t *testing.T) {
	const openers = 8
	dbPath := filepath.Join(t.TempDir(), "index.db")
	db, err := sql.Open("sqlite", dbPath)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE task_commits(id INTEGER PRIMARY KEY AUTOINCREMENT, task_id TEXT NOT NULL,
 commit_hash TEXT NOT NULL, content_hash TEXT NOT NULL DEFAULT '', agent_id TEXT NOT NULL DEFAULT '',
 position INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, sandbox_id TEXT, UNIQUE(task_id,commit_hash))`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	var start, done sync.WaitGroup
	start.Add(1)
	errs := make([]error, openers)
	stores := make([]*Store, openers)
	for i := range openers {
		done.Add(1)
		go func() {
			defer done.Done()
			start.Wait()
			stores[i], errs[i] = New(dbPath, fixedClock())
		}()
	}
	start.Done()
	done.Wait()

	for i, err := range errs {
		assert.NoError(t, err, "opener %d failed", i)
		if stores[i] != nil {
			_ = stores[i].Close()
		}
	}
}
