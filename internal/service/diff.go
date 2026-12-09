package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hyper-swe/mgit/internal/model"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
	"github.com/hyper-swe/mgit/internal/store/index"
)

// DiffService computes diffs between commits and across tasks.
// Refs: FR-11, MGIT-3.2.1
type DiffService struct {
	diffStore   *gitstore.DiffStore
	commitStore *gitstore.CommitStore
	indexStore  *index.Store
}

// NewDiffService creates a DiffService with injected dependencies.
func NewDiffService(ds *gitstore.DiffStore, cs *gitstore.CommitStore, idx *index.Store) *DiffService {
	return &DiffService{
		diffStore:   ds,
		commitStore: cs,
		indexStore:  idx,
	}
}

// DiffCommits computes the file-level diff between two commits.
// Refs: FR-11
func (s *DiffService) DiffCommits(ctx context.Context, fromHash, toHash string) ([]model.FileDiff, error) {
	// Both endpoints can contribute bytes to a patch (including removals).
	// Resolve abbreviations before checking the authoritative local rows.
	var hashes []string
	for _, hash := range []string{fromHash, toHash} {
		source, err := s.commitStore.GetCommit(ctx, hash)
		if err != nil {
			return nil, fmt.Errorf("diff source: %w", err)
		}
		if err := s.indexStore.RequireContentCommit(ctx, source.CommitID); err != nil {
			var unindexed *index.UnindexedContentCommitError
			if errors.As(err, &unindexed) {
				return nil, fmt.Errorf("diff source %s is not an admitted task commit; use `mgit diff --task-id <id>` for a task patch, or select two admitted task commit hashes", unindexed.Hash)
			}
			return nil, fmt.Errorf("diff source: %w", err)
		}
		hashes = append(hashes, source.CommitID)
	}
	diffs, err := s.diffStore.DiffCommits(ctx, hashes[0], hashes[1])
	if err != nil {
		return nil, fmt.Errorf("diff commits: %w", err)
	}
	return diffs, nil
}

// InspectCommitDiff reads retained objects for forensic inspection, including
// pending and legacy commits. It does not authorize export or apply; those
// callers must use the admitted-content methods instead.
func (s *DiffService) InspectCommitDiff(ctx context.Context, parentHash, commitHash string) ([]model.FileDiff, error) {
	diffs, err := s.diffStore.DiffCommits(ctx, parentHash, commitHash)
	if err != nil {
		return nil, fmt.Errorf("inspect commit diff: %w", err)
	}
	return diffs, nil
}

// DiffTask computes the cumulative diff for all commits in a task.
// Returns the diff from before the task's first commit to after its last.
// Refs: FR-11
func (s *DiffService) DiffTask(ctx context.Context, taskID string) ([]model.FileDiff, error) {
	records, err := s.indexStore.GetContentCommits(ctx, taskID)
	if err != nil {
		return nil, fmt.Errorf("diff task %s: get commits: %w", taskID, err)
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("diff task %s: %w", taskID, model.ErrTaskNotFound)
	}

	// Get the first commit's parent as the "before" state
	firstCommit, err := s.commitStore.GetCommit(ctx, records[0].CommitHash)
	if err != nil {
		return nil, fmt.Errorf("diff task %s: get first commit: %w", taskID, err)
	}

	hashes := make([]string, len(records))
	for i, r := range records {
		hashes[i] = r.CommitHash
	}
	tree, err := s.commitStore.BuildSquashTree(ctx, hashes)
	if err != nil {
		return nil, fmt.Errorf("diff task %s: %w", taskID, err)
	}

	// ADR-008 §4: enforce the cumulative diff is taken from the task's PINNED
	// fork-base (equal to the first commit's parent by construction); fail loud
	// if a base move ever shifted it rather than render a wrong diff.
	if err := assertPinnedForkBase(ctx, s.indexStore, taskID, firstCommit.ParentID); err != nil {
		return nil, fmt.Errorf("diff task %s: %w", taskID, err)
	}

	if firstCommit.ParentID == "" {
		// First commit has no parent — return empty diff
		return []model.FileDiff{}, nil
	}

	return s.diffStore.DiffTrees(ctx, tree.BaseTree, tree.Tree)
}

// DiffRange computes the diff over a range of commits.
// Refs: FR-11
func (s *DiffService) DiffRange(ctx context.Context, fromHash, toHash string) ([]model.FileDiff, error) {
	return s.DiffCommits(ctx, fromHash, toHash)
}

// Statistics computes aggregate line change counts for a set of diffs.
// Refs: FR-11
func (s *DiffService) Statistics(diffs []model.FileDiff) model.DiffStatistics {
	var stats model.DiffStatistics
	for _, d := range diffs {
		s := d.Statistics()
		stats.LinesAdded += s.LinesAdded
		stats.LinesRemoved += s.LinesRemoved
	}
	return stats
}

// FormatUnified renders a slice of FileDiffs as a unified diff text suitable
// for terminal display. Each file is shown with a "diff --mgit a/path b/path"
// header followed by an operation marker and its hunks. Hunks show
// DefaultUnifiedContext unchanged lines around each change unless WithContext
// sets another number; the line numbers in each header are the file's own.
// Refs: FR-11, HSWE-17.82.3
func (s *DiffService) FormatUnified(diffs []model.FileDiff, opts ...FormatOption) string {
	o := formatOptions{context: DefaultUnifiedContext}
	for _, opt := range opts {
		opt(&o)
	}
	var b strings.Builder
	for _, d := range diffs {
		fmt.Fprintf(&b, "diff --mgit a/%s b/%s\n", d.Path, d.Path)
		switch d.Operation {
		case model.DiffAdded:
			fmt.Fprintf(&b, "new file: %s\n", d.Path)
		case model.DiffDeleted:
			fmt.Fprintf(&b, "deleted file: %s\n", d.Path)
		case model.DiffModified:
			fmt.Fprintf(&b, "modified: %s\n", d.Path)
		case model.DiffRenamed:
			fmt.Fprintf(&b, "renamed: %s\n", d.Path)
		}
		if d.OldHash != "" || d.NewHash != "" {
			fmt.Fprintf(&b, "--- a/%s (%s)\n", d.Path, shortHash(d.OldHash))
			fmt.Fprintf(&b, "+++ b/%s (%s)\n", d.Path, shortHash(d.NewHash))
		}
		for _, h := range d.Hunks {
			for _, dh := range splitHunk(h, o.context) {
				b.WriteString(dh.header)
				b.WriteByte('\n')
				b.WriteString(dh.body)
			}
		}
	}
	return b.String()
}

// FormatStat renders a per-file summary line for each diff plus an aggregate
// totals line, similar to "git diff --stat".
// Refs: FR-11
func (s *DiffService) FormatStat(diffs []model.FileDiff) string {
	var b strings.Builder
	stats := s.Statistics(diffs)
	for _, d := range diffs {
		fileStats := d.Statistics()
		fmt.Fprintf(&b, " %-40s | %4d +%d -%d\n",
			d.Path,
			fileStats.LinesAdded+fileStats.LinesRemoved,
			fileStats.LinesAdded,
			fileStats.LinesRemoved)
	}
	fmt.Fprintf(&b, " %d files changed, %d insertions(+), %d deletions(-)\n",
		len(diffs), stats.LinesAdded, stats.LinesRemoved)
	return b.String()
}

// shortHash returns the first 8 characters of a hash, or an empty string.
func shortHash(h string) string {
	if len(h) <= 8 {
		return h
	}
	return h[:8]
}

// TaskStepDiff is one delivered step of a task and the files it changed.
type TaskStepDiff struct {
	Record index.CommitRecord
	Files  []model.FileDiff
}

// DiffTaskSteps returns the task's delivered steps in recorded order, each
// with the files it changed relative to the step before it. The first step is
// compared with its parent, the task's pinned fork base, the same base
// DiffTask uses. A step that was retained but not delivered is not listed and
// is never used as a comparison point, so a later step's files are measured
// against the previous delivered step. Unlike DiffCommits it can list the
// first step, whose parent is not itself a task commit. Refs: MGIT-297
func (s *DiffService) DiffTaskSteps(ctx context.Context, taskID string) ([]TaskStepDiff, error) {
	records, err := s.indexStore.GetContentCommits(ctx, taskID)
	if err != nil {
		return nil, fmt.Errorf("diff task steps %s: get commits: %w", taskID, err)
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("diff task steps %s: %w", taskID, model.ErrTaskNotFound)
	}
	steps := make([]TaskStepDiff, 0, len(records))
	for i, rec := range records {
		commit, err := s.commitStore.GetCommit(ctx, rec.CommitHash)
		if err != nil {
			return nil, fmt.Errorf("diff task steps %s: step %d: %w", taskID, rec.Position, err)
		}
		var before string
		if i == 0 {
			if err := assertPinnedForkBase(ctx, s.indexStore, taskID, commit.ParentID); err != nil {
				return nil, fmt.Errorf("diff task steps %s: %w", taskID, err)
			}
			// With no pinned base the check above passes, so also refuse a
			// parent that is, or is built on, an undelivered land commit:
			// the document would name it. Refs: MGIT-297
			if commit.ParentID != "" {
				if err := requireDeliverableHistory(ctx, s.indexStore, s.commitStore, commit.ParentID); err != nil {
					return nil, fmt.Errorf("diff task steps %s: the first step is not known to be built on delivered history; its file list cannot be given without risking a description of an undelivered commit: %w",
						taskID, model.ErrVerificationFailed)
				}
			}
			before = commit.ParentID
		} else {
			// Each step is compared with the previous delivered step, so its
			// git parent must be that step. A step built on a commit that was
			// retained but not delivered would list that commit's files and
			// blob ids under it, which DiffTask leaves out, so it is refused.
			if commit.ParentID != records[i-1].CommitHash {
				return nil, fmt.Errorf("diff task steps %s: step %d is built on a commit that was not delivered; its file list cannot be given without describing that commit: %w",
					taskID, rec.Position, model.ErrVerificationFailed)
			}
			before = records[i-1].CommitHash
		}
		files := []model.FileDiff{}
		if before != "" {
			if files, err = s.diffStore.DiffCommits(ctx, before, rec.CommitHash); err != nil {
				return nil, fmt.Errorf("diff task steps %s: step %d: %w", taskID, rec.Position, err)
			}
		}
		steps = append(steps, TaskStepDiff{Record: rec, Files: files})
	}
	return steps, nil
}
