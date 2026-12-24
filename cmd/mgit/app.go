// Package main is the entry point for the mgit CLI.
// Refs: FR-8, MGIT-4.1.1
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/hyper-swe/mgit/internal/service"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
	"github.com/hyper-swe/mgit/internal/store/index"
	"github.com/hyper-swe/mgit/internal/store/lock"
)

// App holds all initialized services for the CLI.
// Created by OpenApp after mgit init has been run.
// Refs: FR-8
type App struct {
	Repo     *gitstore.Repository
	Index    *index.Store
	Commit   *service.CommitService
	Squash   *service.SquashService
	Rollback *service.RollbackService
	Branch   *service.BranchService
	Verify   *service.VerifyService
	Audit    *service.AuditService
	Config   *service.ConfigService
	Diff     *service.DiffService
	Restore  *service.RestoreService
	Checkout *service.CheckoutService
	Merge    *service.MergeService
	GC       *service.GCService
	Bundle   *service.BundleService
	Sync     *service.SyncService

	// BoundTask is the task ID a linked worktree is bound to (empty for a normal
	// repository). Commands run from inside a worktree default to it. Refs: MGIT-24
	BoundTask string

	// StagedFileLimit is the per-file size (bytes) above which staging is
	// refused, from `limits.max_staged_file_mb`; 0 means the guard is off. Held
	// on the App so `mgit add` enforces exactly what `mgit commit -a` does.
	// Refs: FR-13, MGIT-131
	StagedFileLimit int64

	// storeDir is the directory holding the shared store + file lock (the repo's
	// .mgit, or a worktree's shared parent store). It is where DetachLock builds
	// its per-operation Guarder. Refs: MGIT-46
	storeDir string

	// lockTimeout is how long this process waits for the repo lock, from
	// `locks.timeout_seconds` (default 30s). Refs: FR-4.7, MGIT-120
	lockTimeout time.Duration

	fileLock *lock.FileLock
}

// OpenApp opens an existing mgit repository and initializes all services.
// Acquires a process-level file lock to serialize concurrent CLI access.
// Returns an error if no .mgit/ directory exists or if another mgit process
// holds the lock for longer than the timeout.
func OpenApp(path string) (*App, error) {
	clock := func() time.Time { return time.Now().UTC() }

	// A linked worktree carries a marker pointing at the shared parent store; a
	// normal repo opens its own .mgit. In both cases storeDir is the directory
	// holding the shared objects/refs/index.db/audit/config and the file lock,
	// while repo's root stays at `path` so working files target this dir. ADR-007.
	marker, isWorktree, err := gitstore.ReadWorktreeMarker(path)
	if err != nil {
		return nil, fmt.Errorf("read worktree marker: %w", err)
	}

	storeDir := filepath.Join(path, ".mgit")
	var boundTask string
	if isWorktree {
		storeDir = marker.Store
		boundTask = marker.Task
	} else if boundTask, err = gitstore.ReadBoundTaskInStore(storeDir); err != nil {
		// A sandbox guest's private store carries its worktree's task in
		// place of the host's marker (MGIT-256).
		return nil, fmt.Errorf("read task binding: %w", err)
	}

	// Acquire process-level lock before opening any stores. For a worktree the
	// lock is on the SHARED parent store, so the parent and all its worktrees
	// serialize on one lock (single-writer invariant).
	//
	// The wait is read from the store's config BEFORE acquiring, since no store
	// (including the ConfigService) can be opened until the lock is held. An
	// absent or malformed config yields the 30s default, and the authoritative
	// parse below still reports a malformed file. Refs: FR-4.7, MGIT-120
	lockTimeout := service.LockTimeoutFromConfig(filepath.Join(storeDir, "config.json"))
	fileLock, err := lock.Acquire(storeDir, lockTimeout)
	if err != nil {
		return nil, err
	}

	var repo *gitstore.Repository
	if isWorktree {
		repo, err = gitstore.OpenLinked(path, marker.Store, marker.Branch, clock)
	} else {
		repo, err = gitstore.Open(path, clock)
	}
	if err != nil {
		_ = fileLock.Release()
		return nil, fmt.Errorf("open repository: %w", err)
	}

	mgitDir := storeDir
	dbPath := filepath.Join(mgitDir, "index.db")
	idx, err := index.New(dbPath, clock)
	if err != nil {
		_ = repo.Close()
		_ = fileLock.Release()
		return nil, fmt.Errorf("open index: %w", err)
	}

	cs := gitstore.NewCommitStore(repo)
	bs := gitstore.NewBranchStore(repo)
	ds := gitstore.NewDiffStore(repo)
	ws := gitstore.NewWorktreeStore(repo)
	ms := gitstore.NewMergeStore(repo)
	gcs := gitstore.NewGCStore(repo)
	auditPath := filepath.Join(mgitDir, "audit.log")
	configPath := filepath.Join(mgitDir, "config.json")

	cfgSvc, err := service.NewConfigService(configPath)
	if err != nil {
		_ = idx.Close()
		_ = repo.Close()
		_ = fileLock.Release()
		return nil, fmt.Errorf("load config: %w", err)
	}

	// Audit trail is shared so commit/squash/rollback can record operations
	// surfaced by `mgit audit` (MGIT-20).
	audit := service.NewAuditService(auditPath, clock)

	// Per-file staging size limit, shared by `mgit add` and `mgit commit -a` so
	// one config key governs both staging paths. Refs: MGIT-131
	stagedFileLimit := cfgSvc.GetAll().StagedFileLimitBytes()

	// Complete any content-apply (rollback/cherry-pick) interrupted mid-write:
	// under the lock, before any command logic or auto-resync can observe a
	// tip/disk divergence. Refs: MGIT-54 (review finding H3)
	if err := service.RecoverPendingApply(context.Background(), repo, cs, idx); err != nil {
		_ = idx.Close()
		_ = repo.Close()
		_ = fileLock.Release()
		return nil, fmt.Errorf("recover pending apply: %w", err)
	}

	return &App{
		Repo:  repo,
		Index: idx,
		Commit: service.NewCommitService(repo, cs, idx).
			WithAudit(audit).WithStagedFileLimit(stagedFileLimit),
		Squash: service.NewSquashService(repo, cs, idx).WithAudit(audit).
			// The exporter authors an exported patch: their git identity, read
			// from the project that holds this store (its parent directory)
			// and the global config, never mgit's own. Refs: MGIT-237
			WithPatchAuthor(func() (gitstore.AuthorIdentity, error) {
				return gitstore.ResolveAuthorIdentity(filepath.Dir(mgitDir), os.Getenv)
			}),
		Rollback:        service.NewRollbackService(repo, cs, idx).WithAudit(audit),
		Branch:          service.NewBranchService(repo, bs, idx),
		Verify:          service.NewVerifyService(cs, idx),
		Audit:           audit,
		Config:          cfgSvc,
		Diff:            service.NewDiffService(ds, cs, idx),
		Restore:         service.NewRestoreService(repo, cs, path, idx),
		Checkout:        service.NewCheckoutService(bs, ws, idx).WithCommits(cs),
		Merge:           service.NewMergeService(repo, bs, ms, cs).WithLedger(idx),
		GC:              service.NewGCService(gcs, idx),
		Bundle:          service.NewBundleService(idx, clock),
		Sync:            service.NewSyncService(repo, ws, cs, boundTask, clock),
		BoundTask:       boundTask,
		StagedFileLimit: stagedFileLimit,

		storeDir:    storeDir,
		lockTimeout: lockTimeout,
		fileLock:    fileLock,
	}, nil
}

// DetachLock releases the process lock the App holds for its lifetime and
// returns a Guarder that re-acquires it PER OPERATION on the same store. It is
// how `mgit serve` avoids starving the CLI: a long-lived server must not hold
// the exclusive repo lock for its whole lifetime (MGIT-46), so it detaches the
// lifetime lock at startup and guards each server operation instead. After
// DetachLock the App no longer owns the lock (Close will not release it), so
// only the per-operation guarding serializes access from then on.
//
// It is not only for the server. A CLI command whose lifetime is NOT short —
// `mgit work` / `mgit worktree add`, which materialize a whole worktree and may
// wait on the sandbox daemon — detaches too, and guards just the shared-store
// phase. Holding the lifetime lock across that work starved concurrent agents
// exactly as the server did (MGIT-120).
//
// The caller must not re-enter the lock while inside a guarded region: flock is
// per-open-file-description, so a second acquire in the same process blocks on
// the first.
// Refs: MGIT-46, MGIT-120, ADR-009
func (a *App) DetachLock() *lock.Guarder {
	if a.fileLock != nil {
		_ = a.fileLock.Release()
		a.fileLock = nil
	}
	return lock.NewGuarder(a.storeDir, a.lockTimeout)
}

// Close shuts down all stores and releases the process-level lock.
func (a *App) Close() {
	if a.Index != nil {
		_ = a.Index.Close()
	}
	if a.Repo != nil {
		_ = a.Repo.Close()
	}
	if a.fileLock != nil {
		_ = a.fileLock.Release()
	}
}
