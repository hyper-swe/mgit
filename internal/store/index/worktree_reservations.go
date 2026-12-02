package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/hyper-swe/mgit/internal/model"
)

// WorktreeReservation is a private pending operation, never an active binding.
type WorktreeReservation struct {
	ID, Path, Task, Branch, Commit, Tree, Base, Stage, Identity, Manifest string
}

// PendingWorktree returns one reservation matching the path, task, or branch, or nil if none exists.
func (s *Store) PendingWorktree(ctx context.Context, path, task, branch string) (*WorktreeReservation, error) {
	var r WorktreeReservation
	err := s.ReadTx(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT operation_id,path,task_id,branch_name,source_git_commit,source_git_tree,fork_base,stage_path,publication_identity,manifest FROM worktree_reservations WHERE path=? OR task_id=? OR branch_name=? ORDER BY operation_id LIMIT 1`, path, task, branch).Scan(&r.ID, &r.Path, &r.Task, &r.Branch, &r.Commit, &r.Tree, &r.Base, &r.Stage, &r.Identity, &r.Manifest)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// ReserveWorktree claims the path, task, and branch without creating an active binding.
func (s *Store) ReserveWorktree(ctx context.Context, r WorktreeReservation) error {
	return s.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO worktree_reservations(operation_id,path,task_id,branch_name,source_git_commit,source_git_tree,fork_base,stage_path,publication_identity,manifest) VALUES(?,?,?,?,?,?,?,?,?,?)`, r.ID, r.Path, r.Task, r.Branch, r.Commit, r.Tree, r.Base, r.Stage, r.Identity, r.Manifest)
		return err
	})
}

func removeReservation(ctx context.Context, tx *sql.Tx, r WorktreeReservation) error {
	res, err := tx.ExecContext(ctx, `DELETE FROM worktree_reservations WHERE operation_id=? AND path=? AND task_id=? AND branch_name=? AND fork_base=? AND publication_identity=? AND manifest=?`, r.ID, r.Path, r.Task, r.Branch, r.Base, r.Identity, r.Manifest)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("worktree reservation no longer matches operation %s", r.ID)
	}
	return nil
}

// CancelWorktree releases a matching reservation without modifying the filesystem.
func (s *Store) CancelWorktree(ctx context.Context, r WorktreeReservation) error {
	return s.WriteTx(ctx, func(tx *sql.Tx) error { return removeReservation(ctx, tx, r) })
}

// FinishWorktree consumes exactly this operation and records its provenance in
// the same transaction. An insert failure restores the reservation.
func (s *Store) FinishWorktree(ctx context.Context, r WorktreeReservation, agent string) (*model.WorktreeInfo, error) {
	now := s.clock().UTC()
	err := s.WriteTx(ctx, func(tx *sql.Tx) error {
		if err := removeReservation(ctx, tx, r); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO worktrees(path,task_id,branch_name,agent_id,created_at,fork_base,source_git_commit,source_git_tree) VALUES(?,?,?,?,?,?,?,?)`, r.Path, r.Task, r.Branch, agent, now.Format(time.RFC3339), r.Base, r.Commit, r.Tree)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &model.WorktreeInfo{Path: r.Path, Name: model.DeriveNameFromPath(r.Path), TaskID: r.Task, Branch: r.Branch, AgentID: agent, CreatedAt: now, ForkBase: r.Base, SourceGitCommit: r.Commit, SourceGitTree: r.Tree}, nil
}
