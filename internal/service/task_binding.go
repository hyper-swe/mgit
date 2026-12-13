package service

import (
	"fmt"

	"github.com/hyper-swe/mgit/internal/model"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
)

// taskForWrite returns the task a write through repo belongs to. In a
// repository bound to a task, an empty taskID takes the bound task and any
// other task is refused; elsewhere taskID is returned unchanged.
// Refs: FR-16, MGIT-24, MGIT-177.1
func taskForWrite(repo *gitstore.Repository, taskID string) (string, error) {
	bound, err := repo.BoundTask()
	if err != nil {
		return "", fmt.Errorf("read task binding: %w", err)
	}
	switch {
	case bound == "" || taskID == bound:
		return taskID, nil
	case taskID == "":
		return bound, nil
	default:
		return "", fmt.Errorf("%w: worktree is bound to task %s, not %s",
			model.ErrTaskMismatch, bound, taskID)
	}
}
