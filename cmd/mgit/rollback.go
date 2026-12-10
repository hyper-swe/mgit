package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/service"
)

// rollbackCmd implements mgit rollback. Refs: FR-8.10, FR-6.2, MGIT-4.2.1, HSWE-17.82.2
func rollbackCmd() *cobra.Command {
	var taskID, reason, commitHash, toCommit string
	var dryRun, formatJSON bool

	cmd := &cobra.Command{
		Use:   "rollback [commit-hash]",
		Short: "Undo a task, or its steps after a commit (creates revert commit)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			// --to-commit is an alias for --commit.
			if toCommit != "" && commitHash == "" {
				commitHash = toCommit
			}
			// A positional commit hash is equivalent to --commit, mirroring
			// `mgit show <hash>`; the positional wins if both are supplied.
			commitHash = firstNonEmpty(argAt(args, 0), commitHash)

			// Open the App ONCE and reuse it for both resolving the task from a
			// commit hash and performing the rollback. Opening twice would make the
			// second open contend with the first's still-held process file lock
			// (held until the deferred Close), stalling for the lock timeout. MGIT-25
			app, err := openAppFromCwd()
			if err != nil {
				return err
			}
			defer app.Close()

			ctx := context.Background()

			// --commit / positional hash: resolve the task ID from that commit.
			if commitHash != "" && taskID == "" {
				c, err := app.Commit.GetCommit(ctx, commitHash)
				if err != nil {
					return fmt.Errorf("rollback --commit: resolve commit: %w", err)
				}
				taskID = c.TaskID.String()
			}

			if taskID == "" {
				return fmt.Errorf("a commit hash (positional or --commit) or --task-id is required")
			}

			// In a linked worktree the revert lands on the bound branch, so a
			// rollback there is constrained to the bound task — rolling back a
			// different task would mis-attribute the revert. Refs: MGIT-24
			if app.BoundTask != "" && taskID != app.BoundTask {
				return fmt.Errorf("%w: worktree is bound to task %s, not %s",
					model.ErrTaskMismatch, app.BoundTask, taskID)
			}

			req := service.RollbackRequest{
				TaskID:     taskID,
				SourceHash: commitHash,
				Reason:     reason,
				DryRun:     dryRun,
			}
			if dryRun && !formatJSON {
				preview, err := app.Rollback.PreviewRollback(ctx, req)
				if err != nil {
					return fmt.Errorf("rollback: %w", err)
				}
				_, _ = fmt.Fprint(os.Stdout, formatRollbackPreview(preview))
				return nil
			}
			revert, err := app.Rollback.RollbackTask(ctx, req)
			if err != nil {
				return fmt.Errorf("rollback: %w", err)
			}

			if formatJSON {
				return json.NewEncoder(os.Stdout).Encode(revert)
			}
			_, _ = fmt.Fprintf(os.Stdout, "[%s] %s\n", revert.ShortID(), revert.Message)
			return nil
		},
	}

	bindTaskIDFlag(cmd, &taskID, "Task to rollback (required unless --commit is set)")
	// --reason deliberately gets NO -F counterpart, unlike commit/squash/merge
	// (MGIT-105, MGIT-106). Those flags carry a message that is recorded as the
	// commit's message verbatim, so "the bytes you supplied are the bytes on
	// record" is a contract that can be kept. A reason is not a message: the
	// service interpolates it into a generated single-line summary,
	// `[MGIT:<task>] Revert: <reason> (<n> commits)`, so a multi-line reason
	// would break that line's shape and a byte-identity promise would be a lie.
	// It also stays in the store: the squash message mgit generates names a
	// rollback only as "rolled back step N", so --to-git and `export --format
	// git` never carry the reason. The reason lives in the revert commit and the
	// audit trail. A reason is one clause explaining a backout; it stays short
	// text. If that ever proves wrong, bindMessageFlags/resolveMessage are one
	// call away.
	// Refs: FR-8.10, MGIT-106, MGIT-329
	cmd.Flags().StringVar(&reason, "reason", "", "Reason for rollback (short text). It is recorded in the revert commit and the audit trail (`mgit audit`); a squash or git export says only \"rolled back step N\"")
	cmd.Flags().StringVar(&commitHash, "commit", "", "Return the task to this step: undo only the task's later steps (resolves task ID automatically)")
	cmd.Flags().StringVar(&toCommit, "to-commit", "", "Alias for --commit")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview without making changes")
	cmd.Flags().BoolVar(&formatJSON, "json", false, "Output as JSON")
	return cmd
}

// formatRollbackPreview renders a dry run: the revert it would create, the
// steps it would undo and what it would do to each file.
// Refs: FR-6, HSWE-17.82.2
func formatRollbackPreview(p *service.RollbackPreview) string {
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "[dry-run] Would create revert: %s\n", p.Revert.Message)
	_, _ = fmt.Fprintf(&b, "Steps to undo (%d):\n", len(p.Steps))
	for _, st := range p.Steps {
		subject, _, _ := strings.Cut(st.Message, "\n")
		_, _ = fmt.Fprintf(&b, "  %s %s\n", shortHash(st.Hash), subject)
	}
	_, _ = fmt.Fprintf(&b, "Files (%d):\n", len(p.Revert.FileDiffs))
	for _, d := range p.Revert.FileDiffs {
		_, _ = fmt.Fprintf(&b, "  %s: %s\n", rollbackFileAction(d.Operation), d.Path)
	}
	return b.String()
}

// rollbackFileAction names what the revert does to a file.
func rollbackFileAction(op model.DiffOperation) string {
	switch op {
	case model.DiffAdded:
		return "restored"
	case model.DiffDeleted:
		return "deleted"
	default:
		return "modified"
	}
}
