package index

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// The worktrees table's UNIQUE constraints are what ENFORCE the FR-16
// exclusivity rules between concurrent `mgit work` processes — they are the
// single point at which a race is decided, now that the repo lock no longer
// wraps a whole provision (MGIT-120). A loser must therefore learn WHICH rule
// refused it, by name, not read a raw SQLite constraint string.
// Refs: FR-16, MGIT-120

func TestInsertWorktree_DuplicateTaskID_ReturnsTaskAlreadyBound(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()

	first := &model.WorktreeInfo{Path: "/tmp/wt-a", Branch: "task/T-1", TaskID: "T-1", AgentID: "a1"}
	require.NoError(t, store.InsertWorktree(ctx, first))

	second := &model.WorktreeInfo{Path: "/tmp/wt-b", Branch: "other", TaskID: "T-1", AgentID: "a2"}
	err := store.InsertWorktree(ctx, second)

	require.ErrorIs(t, err, model.ErrTaskAlreadyBound)
	assert.Contains(t, err.Error(), "T-1")
	assert.Contains(t, err.Error(), "/tmp/wt-a", "the refusal must name the worktree already holding the task")
}

func TestInsertWorktree_DuplicateBranch_ReturnsBranchInUse(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()

	first := &model.WorktreeInfo{Path: "/tmp/wt-a", Branch: "task/SHARED", TaskID: "T-1", AgentID: "a1"}
	require.NoError(t, store.InsertWorktree(ctx, first))

	second := &model.WorktreeInfo{Path: "/tmp/wt-b", Branch: "task/SHARED", TaskID: "T-2", AgentID: "a2"}
	err := store.InsertWorktree(ctx, second)

	require.ErrorIs(t, err, model.ErrBranchInUse)
	assert.Contains(t, err.Error(), "task/SHARED")
	assert.Contains(t, err.Error(), "/tmp/wt-a", "the refusal must name the worktree already on the branch")
}

func TestInsertWorktree_DuplicatePath_ReturnsWorktreeExists(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()

	first := &model.WorktreeInfo{Path: "/tmp/wt-a", Branch: "task/T-1", TaskID: "T-1", AgentID: "a1"}
	require.NoError(t, store.InsertWorktree(ctx, first))

	second := &model.WorktreeInfo{Path: "/tmp/wt-a", Branch: "task/T-2", TaskID: "T-2", AgentID: "a2"}
	err := store.InsertWorktree(ctx, second)

	require.ErrorIs(t, err, model.ErrWorktreeExists)
	assert.Contains(t, err.Error(), "/tmp/wt-a")
}

// TestInsertWorktree_ConcurrentSameTask_ExactlyOneWinner drives the constraint
// the way the fix relies on it: many goroutines claiming one task against one
// store. Exactly one insert may succeed and every other must be refused by
// name — this is what keeps the narrowed lock safe. Refs: FR-16, MGIT-120
func TestInsertWorktree_ConcurrentSameTask_ExactlyOneWinner(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()

	const claimants = 8
	errs := make([]error, claimants)
	done := make(chan int, claimants)
	for i := range claimants {
		go func(idx int) {
			errs[idx] = store.InsertWorktree(ctx, &model.WorktreeInfo{
				Path:   "/tmp/wt-" + string(rune('a'+idx)),
				Branch: "branch-" + string(rune('a'+idx)),
				TaskID: "CONTESTED", AgentID: "agent",
			})
			done <- idx
		}(i)
	}
	for range claimants {
		<-done
	}

	winners := 0
	for _, err := range errs {
		if err == nil {
			winners++
			continue
		}
		assert.ErrorIs(t, err, model.ErrTaskAlreadyBound, "a loser must be refused by name")
	}
	assert.Equal(t, 1, winners, "exactly one claimant may bind the task")

	all, err := store.ListWorktrees(ctx)
	require.NoError(t, err)
	assert.Len(t, all, 1, "the registry must hold exactly one worktree for the contested task")
}

// A pending publication is not a usable binding. Its ownership must, however,
// survive closing the store and exclude every competing claim until recovery.
func TestPendingWorktreeReservationSurvivesReopen(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "index.db")
	first, err := New(dbPath, fixedClock())
	require.NoError(t, err)
	t.Cleanup(func() { _ = first.Close() })
	reserved := model.WorktreeInfo{Path: "/work/a", TaskID: "A", Branch: "task/A"}
	insertPending := func(s *Store, id string, w model.WorktreeInfo) error {
		return s.WriteTx(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO worktree_reservations
    (operation_id,path,task_id,branch_name,source_git_commit,source_git_tree)
    VALUES (?,?,?,?,?,?)`, id, w.Path, w.TaskID, w.Branch,
				"1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222")
			return err
		})
	}
	require.NoError(t, insertPending(first, "owner", reserved), "record the first exact claim")
	require.NoError(t, first.Close())
	reopened, err := New(dbPath, fixedClock())
	require.NoError(t, err)
	t.Cleanup(func() { _ = reopened.Close() })
	active, err := reopened.ListWorktrees(ctx)
	require.NoError(t, err)
	require.Empty(t, active, "a reservation must not appear as a usable worktree")
	for _, tc := range []struct {
		name string
		w    model.WorktreeInfo
	}{
		{"path", model.WorktreeInfo{Path: reserved.Path, TaskID: "B", Branch: "task/B"}},
		{"task", model.WorktreeInfo{Path: "/work/b", TaskID: reserved.TaskID, Branch: "task/B"}},
		{"branch", model.WorktreeInfo{Path: "/work/b", TaskID: "B", Branch: reserved.Branch}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Error(t, insertPending(reopened, "challenger", tc.w), "competing exact claim")
			require.Error(t, reopened.InsertWorktree(ctx, &tc.w), "competing ordinary claim")
		})
	}
	// Prove that the refusal is selective, not an index that rejects all writes.
	other := model.WorktreeInfo{Path: "/work/c", TaskID: "C", Branch: "task/C"}
	require.NoError(t, reopened.InsertWorktree(ctx, &other))
	require.Error(t, insertPending(reopened, "over-active", other), "exact claim over active binding")
	require.NoError(t, reopened.ReadTx(ctx, func(tx *sql.Tx) error {
		var id string
		err := tx.QueryRowContext(ctx, `SELECT operation_id FROM worktree_reservations WHERE path=?`, reserved.Path).Scan(&id)
		if err == nil {
			require.Equal(t, "owner", id)
		}
		return err
	}))
}
