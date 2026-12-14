// Package service implements the business logic layer for mgit.
// Services orchestrate go-git and SQLite stores. Handlers (CLI, API, MCP)
// call services — never stores directly.
// Refs: FR-2, FR-3, MGIT-3.1.1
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

// CreateCommitRequest holds the parameters for creating a new commit.
// Refs: FR-2, FR-3
type CreateCommitRequest struct {
	TaskID    string           `json:"task_id"`
	AgentID   string           `json:"agent_id"`
	SessionID string           `json:"session_id,omitempty"`
	Message   string           `json:"message,omitempty"`
	FileDiffs []model.FileDiff `json:"file_diffs,omitempty"`
	Branch    string           `json:"branch,omitempty"`

	// StageAll stages every working-tree change (including new files) before
	// committing, collapsing the stage-then-commit loop into one call. Refs: MGIT-77
	StageAll bool `json:"stage_all,omitempty"`

	// AllowEmpty permits a commit whose tree is identical to its parent's.
	// Off by default: a commit that records nothing but returns a hash is a
	// false success signal (MGIT-77). Refs: FR-2, MGIT-77
	AllowEmpty bool `json:"allow_empty,omitempty"`

	// AllowLarge waives the per-file staging size limit for this call — the
	// escape hatch for a legitimately large file. Refs: FR-2.6b, MGIT-131
	AllowLarge bool `json:"allow_large,omitempty"`
}

// CommitService orchestrates commit creation across go-git and SQLite.
// Refs: FR-2, FR-3, MGIT-3.1.1
type CommitService struct {
	commitStore *gitstore.CommitStore
	indexStore  *index.Store
	repo        *gitstore.Repository
	audit       *AuditService

	// maxStagedFileBytes is the per-file size above which a StageAll commit
	// refuses to stage. Defaults to gitstore.DefaultMaxStagedFileBytes so every
	// surface inherits the guard even if it never reads a config file.
	// Refs: MGIT-131
	maxStagedFileBytes int64
}

// NewCommitService creates a CommitService with injected dependencies.
func NewCommitService(repo *gitstore.Repository, cs *gitstore.CommitStore, idx *index.Store) *CommitService {
	return &CommitService{
		commitStore:        cs,
		indexStore:         idx,
		repo:               repo,
		maxStagedFileBytes: gitstore.DefaultMaxStagedFileBytes,
	}
}

// WithStagedFileLimit overrides the per-file staging size limit (bytes) that
// `commit -a` enforces, from `limits.max_staged_file_mb`. A value <= 0 disables
// the guard. Returns the receiver for fluent wiring. Refs: FR-13, MGIT-131
func (s *CommitService) WithStagedFileLimit(limit int64) *CommitService {
	s.maxStagedFileBytes = limit
	return s
}

// WithAudit attaches an AuditService so successful commits are recorded in the
// append-only audit trail surfaced by `mgit audit`. Returns the receiver for
// fluent wiring. If unset, commits proceed without an audit entry.
// Refs: FR-12, MGIT-20
func (s *CommitService) WithAudit(a *AuditService) *CommitService {
	s.audit = a
	return s
}

// CreateCommit creates a new micro-commit, storing it in both go-git
// and the SQLite index. Auto-generates a message if none provided.
//
// With req.StageAll the working tree is staged first, so one call records a
// step. A commit that would record no change (its tree identical to its
// parent's) is REFUSED with model.ErrNothingToCommit unless req.AllowEmpty is
// set. That refusal is the point of MGIT-77: returning a commit hash for work
// that was never captured hands an agent the success signal for a lost
// checkpoint. Refs: FR-2, FR-3, ADR-002, MGIT-77
func (s *CommitService) CreateCommit(ctx context.Context, req CreateCommitRequest) (*model.Commit, error) {
	var err error
	if req.TaskID, err = taskForWrite(s.repo, req.TaskID); err != nil {
		return nil, fmt.Errorf("create commit: %w", err)
	}

	// Validate task ID
	taskID, err := model.ParseTaskID(req.TaskID)
	if err != nil {
		return nil, fmt.Errorf("create commit: %w", err)
	}

	if err := s.stageAll(ctx, req); err != nil {
		return nil, err
	}

	if err := s.rejectEmptyCommit(req); err != nil {
		return nil, err
	}

	// Auto-generate message if not provided
	message := req.Message
	if message == "" {
		message = autoMessage(req.TaskID, req.FileDiffs)
	}
	// Prefix with task ID per FR-2
	if !strings.HasPrefix(message, "[MGIT:") {
		message = fmt.Sprintf("[MGIT:%s] %s", req.TaskID, message)
	}

	// Build the commit model
	commit := &model.Commit{
		TaskID:     taskID,
		AgentID:    req.AgentID,
		SessionID:  req.SessionID,
		Message:    message,
		FileDiffs:  req.FileDiffs,
		CommitType: model.CommitTypeNormal,
		CreatedBy:  req.AgentID,
		Branch:     req.Branch,
	}

	// Store in go-git (sets CommitID, ContentHash, CreatedAt, ParentID)
	hash, err := s.commitStore.CreateCommit(ctx, commit)
	if err != nil {
		return nil, fmt.Errorf("create commit in git: %w", err)
	}

	// Get position for this task (number of existing commits)
	existing, err := s.indexStore.GetTaskCommits(ctx, req.TaskID)
	if err != nil {
		return nil, fmt.Errorf("get existing commits: %w", err)
	}
	position := len(existing)

	// Store in SQLite index
	err = s.indexStore.AppendTaskCommit(ctx, index.TaskCommitInsert{
		TaskID: req.TaskID, CommitHash: hash, AgentID: req.AgentID, Position: position, Origin: index.OriginHost,
		ContentHash: commit.ContentHash, ContentHashVersion: commit.ContentHashVersion,
		HashedDiffs: commit.HashedFileDiffs(),
	})
	if err != nil {
		return nil, fmt.Errorf("index commit: %w", err)
	}

	// Record the operation in the append-only audit trail (MGIT-20).
	if err := s.logAudit(commit); err != nil {
		return nil, fmt.Errorf("audit commit: %w", err)
	}

	return commit, nil
}

// stageAll stages the whole working tree for a `commit -a`, under the per-file
// size limit unless the caller waived it with AllowLarge. A size refusal is
// returned UNWRAPPED: it already names the file, its size and both overrides,
// and burying that behind "create commit: stage all changes:" costs the reader
// the remedy — the same reason MGIT-77's refusal silences the usage dump.
// Refs: FR-2.6b, MGIT-131, MGIT-77
func (s *CommitService) stageAll(ctx context.Context, req CreateCommitRequest) error {
	if !req.StageAll {
		return nil
	}
	limit := s.maxStagedFileBytes
	if req.AllowLarge {
		limit = 0
	}
	ws := gitstore.NewWorktreeStore(s.repo).WithMaxStagedFileBytes(limit)
	if err := ws.Add(ctx, "."); err != nil {
		if errors.Is(err, model.ErrFileTooLarge) {
			return err
		}
		return fmt.Errorf("create commit: stage all changes: %w", err)
	}
	return nil
}

// rejectEmptyCommit returns model.ErrNothingToCommit when the staging set would
// produce a tree identical to the current branch tip's — i.e. the commit would
// record nothing — unless the caller asked for an empty commit explicitly.
//
// The tree comparison itself is the store's StagedTreeMatchesHead (the same
// primitive the ADR-008 resync already uses to avoid appending a no-op base
// commit); the POLICY of refusing lives here, in the service, so every surface
// (CLI, MCP, REST) inherits it. Refs: FR-2, MGIT-77, MGIT-35
func (s *CommitService) rejectEmptyCommit(req CreateCommitRequest) error {
	if req.AllowEmpty {
		return nil
	}
	unchanged, err := s.commitStore.StagedTreeMatchesHead()
	if err != nil {
		return fmt.Errorf("create commit: check staged changes: %w", err)
	}
	if unchanged {
		return fmt.Errorf("%w: no staged changes (the commit tree would be identical to its parent)",
			model.ErrNothingToCommit)
	}
	return nil
}

// logAudit appends a CREATE_COMMIT entry to the audit trail. No-op when no
// AuditService is wired. Refs: FR-12, MGIT-20
func (s *CommitService) logAudit(c *model.Commit) error {
	if s.audit == nil {
		return nil
	}
	return s.audit.LogOperation(AuditEntry{
		Operation: AuditCreateCommit,
		AgentID:   c.AgentID,
		TaskID:    c.TaskID.String(),
		CommitID:  c.CommitID,
	})
}

// GetCommit retrieves a commit by hash (full or unambiguous abbreviated
// prefix) and enriches it with authoritative provenance from the index: the
// ADR-002 content_hash recorded at create time, plus the task_id as a fallback
// when the git message carried no [MGIT:] tag. show/log/cherry-pick rely on
// these fields being populated. Refs: FR-3, FR-4, ADR-002, MGIT-18, MGIT-19
func (s *CommitService) GetCommit(ctx context.Context, hash string) (*model.Commit, error) {
	c, err := s.commitStore.GetCommit(ctx, hash)
	if err != nil {
		return nil, err
	}
	if err := s.enrichProvenance(ctx, c); err != nil {
		return nil, err
	}
	return c, nil
}

// ListCommits returns all commits reachable from HEAD, each enriched with its
// indexed content_hash and task_id so `mgit log` surfaces full provenance.
// Refs: FR-3, FR-4, ADR-002, MGIT-19
func (s *CommitService) ListCommits(ctx context.Context) ([]*model.Commit, error) {
	commits, err := s.commitStore.ListCommits(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range commits {
		if err := s.enrichProvenance(ctx, c); err != nil {
			return nil, err
		}
	}
	return commits, nil
}

// enrichProvenance binds a commit's authoritative ADR-002 content_hash (and,
// when missing, its task_id) from the SQLite index. A commit simply absent
// from the index (ErrTaskNotFound — e.g. mgit's own initial system commit) is
// left as-is and is not an error. A genuine index/DB failure IS propagated:
// on this audit/provenance read path, silently returning blank provenance for
// a corrupt index would hide an integrity problem. The content_hash cannot be
// recomputed from the git object alone (it covers the file diffs the object
// does not carry), so the index is its sole authoritative source on read.
// Refs: FR-4, ADR-002, MGIT-19
func (s *CommitService) enrichProvenance(ctx context.Context, c *model.Commit) error {
	taskID, contentHash, hashVersion, err := s.indexStore.GetCommitProvenance(ctx, c.CommitID)
	if errors.Is(err, model.ErrTaskNotFound) {
		return nil // not indexed (e.g. initial system commit); leave parsed fields
	}
	if err != nil {
		return fmt.Errorf("enrich provenance for %s: %w", c.CommitID, err)
	}
	c.ContentHash, c.ContentHashVersion = contentHash, hashVersion
	if c.TaskID.IsZero() {
		if tid, perr := model.ParseTaskID(taskID); perr == nil {
			c.TaskID = tid
		}
	}
	return nil
}

// GetTaskCommits returns all commits for a given task ID.
// Refs: FR-4
func (s *CommitService) GetTaskCommits(ctx context.Context, taskID string) ([]index.CommitRecord, error) {
	return s.indexStore.GetTaskCommits(ctx, taskID)
}

// GetLabeledTaskCommits returns a task's ledger rows with their delivery
// labels, for readers that print them. Refs: FR-4, MGIT-323.6
func (s *CommitService) GetLabeledTaskCommits(ctx context.Context, taskID string) ([]index.LabeledCommit, error) {
	return s.indexStore.GetLabeledTaskCommits(ctx, taskID)
}

// CommitDelivery labels one commit hash, or returns "" when no ledger row
// names it. Refs: MGIT-323.6
func (s *CommitService) CommitDelivery(ctx context.Context, hash string) (index.Delivery, error) {
	return s.indexStore.CommitDelivery(ctx, hash)
}

// autoMessage generates a commit message from file diffs.
func autoMessage(taskID string, diffs []model.FileDiff) string {
	if len(diffs) == 0 {
		return fmt.Sprintf("Task %s: empty commit", taskID)
	}
	if len(diffs) == 1 {
		return fmt.Sprintf("%s %s", diffs[0].Operation, diffs[0].Path)
	}
	return fmt.Sprintf("%d files changed", len(diffs))
}

// RequireContentSource resolves a source before CLI preparatory mutations (for
// example cherry-pick --onto checkout), not only before the final commit.
func (s *CommitService) RequireContentSource(ctx context.Context, hash string) error {
	c, err := s.commitStore.GetCommit(ctx, hash)
	if err != nil {
		return err
	}
	return s.indexStore.RequireContentCommit(ctx, c.CommitID)
}
