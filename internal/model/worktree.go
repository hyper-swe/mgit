package model

import (
	"context"
	"path/filepath"
	"time"
)

// WorktreeInfo represents a linked worktree for multi-agent development.
// Each worktree is bound to exactly one task and one branch.
// Refs: FR-16, MGIT-8.1.1
type WorktreeInfo struct {
	Path         string    `json:"path"`
	Name         string    `json:"name"`
	Branch       string    `json:"branch"`
	TaskID       string    `json:"task_id"`
	AgentID      string    `json:"agent_id,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	LastCommitAt time.Time `json:"last_commit_at,omitempty"`
	// ForkBase is the .mgit base commit this task forked from, pinned at
	// creation. squash/diff compute against it so a later base resync never
	// corrupts the task's net change (ADR-008 §4). Refs: MGIT-35
	ForkBase        string `json:"fork_base,omitempty"`
	SourceGitCommit string `json:"source_git_commit,omitempty"`
	SourceGitTree   string `json:"source_git_tree,omitempty"`
	// Prunable reports that the registered path no longer exists on disk: the
	// row is stale and `mgit worktree prune` clears it — git's word for the
	// same state. Computed by the service's List from the filesystem, never
	// stored: the registry records what was registered, the listing says what
	// is still there. Refs: MGIT-194, FR-16
	Prunable bool `json:"prunable,omitempty"`
	// UncommittedPaths are the checkout's paths git had not committed when
	// this NEW worktree was created, and UncommittedIncluded says whether they
	// went into the task's base (--include-uncommitted) or were left out (the
	// default). Reported at creation, never stored. Refs: MGIT-283
	UncommittedPaths    []string `json:"uncommitted_paths,omitempty"`
	UncommittedIncluded bool     `json:"uncommitted_included,omitempty"`
	// SkippedNestedStores names, sorted and once each, the `.mgit` folders
	// committed below the project root whose contents were left out of this
	// NEW worktree's base: another store's data, not the project's content.
	// Reported at creation, never stored.
	SkippedNestedStores []string `json:"skipped_nested_stores,omitempty"`
}

// Validate checks that the WorktreeInfo has required fields.
// Refs: FR-16
func (w WorktreeInfo) Validate() error {
	if w.Path == "" {
		return &ValidationError{Field: "path", Message: "must not be empty"}
	}
	return validateTaskIDField(w.TaskID)
}

// DeriveNameFromPath extracts the worktree name from its filesystem path.
func DeriveNameFromPath(path string) string {
	return filepath.Base(path)
}

// WorktreeAddOptions holds parameters for creating a new worktree.
// Refs: FR-16
type WorktreeAddOptions struct {
	Path    string `json:"path"`
	TaskID  string `json:"task_id"`
	AgentID string `json:"agent_id,omitempty"`
	Branch  string `json:"branch,omitempty"`
	// Base, when non-empty, pins the task's fork-base to an explicit ref
	// (`mgit work --base <ref>`) for deliberate hotfix/release work instead of
	// the auto-resynced local base (ADR-008 §4). Refs: MGIT-35
	Base string `json:"base,omitempty"`
	// IncludeUncommitted captures the checkout's uncommitted state into a NEW
	// task's base (`mgit work --include-uncommitted`). Without it the base is
	// git's committed tree (MGIT-283, ADR-008 §2 as amended). Refs: MGIT-283
	IncludeUncommitted bool `json:"include_uncommitted,omitempty"`
}

// Validate checks the add options.
func (o WorktreeAddOptions) Validate() error {
	if o.Path == "" {
		return &ValidationError{Field: "path", Message: "must not be empty"}
	}
	return validateTaskIDField(o.TaskID)
}

// WorktreeManager defines the pluggable interface for worktree operations.
// v1 is mgit-managed (filesystem + SQLite). v2 may use go-git v6 native.
// Refs: FR-16.10, ADR-004
type WorktreeManager interface {
	Add(ctx context.Context, opts WorktreeAddOptions) (*WorktreeInfo, error)
	List(ctx context.Context) ([]WorktreeInfo, error)
	Remove(ctx context.Context, path string, force bool) error
	Prune(ctx context.Context, dryRun bool) ([]string, error)
	Resolve(ctx context.Context, path string) (*WorktreeInfo, error)
}
