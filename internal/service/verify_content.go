package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/store/index"
)

// ContentReport is the outcome of recomputing content_hash over ledger rows.
type ContentReport struct {
	Verified int
	// NotChecked holds the commits of rows written without their diffs. They
	// are neither verified nor failed.
	NotChecked []string
	Failures   []string
}

// Summary says what was and was not recomputed.
func (r ContentReport) Summary() string {
	return fmt.Sprintf("%d verified, %d not checked (diffs not stored)", r.Verified, len(r.NotChecked))
}

// VerifyContent recomputes content_hash for a task's rows, or for every row
// when taskID is empty. Refs: ADR-002, MGIT-11.12.8
func (s *VerifyService) VerifyContent(ctx context.Context, taskID string) (ContentReport, error) {
	var report ContentReport
	rows, err := s.indexStore.GetHashRows(ctx, taskID)
	if err != nil {
		return report, fmt.Errorf("verify content: %w", err)
	}
	for _, row := range rows {
		switch {
		case !model.KnownContentHashVersion(row.ContentHashVersion):
			report.Failures = append(report.Failures, fmt.Sprintf(
				"commit %s: unknown content_hash_version %d; a newer mgit may be needed",
				row.CommitHash, row.ContentHashVersion))
		case !row.HasDiffs:
			report.NotChecked = append(report.NotChecked, row.CommitHash)
		default:
			if problem := s.recompute(ctx, row); problem != "" {
				report.Failures = append(report.Failures, fmt.Sprintf("commit %s: %s", row.CommitHash, problem))
			} else {
				report.Verified++
			}
		}
	}
	return report, nil
}

// recompute rebuilds the hashed fields from the git object, the row and the
// stored diffs, and says what is wrong, or "".
func (s *VerifyService) recompute(ctx context.Context, row index.HashRow) string {
	if row.Packed == nil {
		return "stored diffs are missing"
	}
	diffs, err := index.UnpackDiffs(row.Packed)
	if err != nil {
		return err.Error()
	}
	commit, err := s.commitStore.GetCommit(ctx, row.CommitHash)
	if err != nil {
		return err.Error()
	}
	commit.TaskID, err = model.ParseTaskID(row.TaskID)
	if err != nil {
		return err.Error()
	}
	// git trims the author name; the row holds the agent id as it was hashed.
	if strings.TrimSpace(row.AgentID) == commit.AgentID {
		commit.AgentID = row.AgentID
	}
	commit.ContentHashVersion = row.ContentHashVersion
	if commit.ContentHashWith(diffs) != row.ContentHash {
		return "content_hash mismatch"
	}
	return ""
}
