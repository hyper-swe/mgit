package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/hyper-swe/mgit/internal/model"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
	"github.com/hyper-swe/mgit/internal/store/index"
	"github.com/hyper-swe/mgit/internal/store/lock"
	"github.com/hyper-swe/mgit/internal/store/publish"
)

// WorktreeService orchestrates worktree lifecycle with task binding.
// Wraps the SQLite worktree registry and coordinates with BranchService.
// Refs: FR-16, MGIT-8.2.1
type WorktreeService struct {
	indexStore *index.Store
	branch     *BranchService
	worktree   *gitstore.WorktreeStore
	repo       *gitstore.Repository
	commits    *gitstore.CommitStore
	sync       *SyncService
	clock      func() time.Time
	// locker, when set, is acquired around the SHARED-STORE phase of Add and
	// released before the per-worktree phase. It is nil for callers that
	// already hold the process lock for their whole operation (the MCP/REST
	// middleware, unit tests), which must NOT re-acquire it: flock is
	// per-open-file-description, so a second acquire inside the same process
	// would block on itself. Refs: MGIT-120, ADR-009
	locker           *lock.Guarder
	publishDirectory func(stage, dest string) error
}

// NewWorktreeService creates a WorktreeService with injected dependencies. The
// WorktreeStore is used to materialize a new worktree's branch source onto disk
// (MGIT-17).
func NewWorktreeService(idx *index.Store, branch *BranchService, wt *gitstore.WorktreeStore, clock func() time.Time) *WorktreeService {
	return &WorktreeService{
		publishDirectory: publish.Directory,
		indexStore:       idx,
		branch:           branch,
		worktree:         wt,
		clock:            clock,
	}
}

// WithSync attaches the auto-housekeeping dependencies (ADR-008, MGIT-35): a
// new task forks from git's committed tree (fork_base.go), or, opted in,
// from the checkout's captured working state (MGIT-283), and repo/commits
// resolve+pin the per-task fork-base. Returns the
// receiver for fluent wiring. When unset, Add behaves as before (no auto-sync,
// empty fork-base) so legacy callers/tests keep working. Refs: MGIT-35
func (s *WorktreeService) WithSync(sync *SyncService, repo *gitstore.Repository, cs *gitstore.CommitStore) *WorktreeService {
	s.sync = sync
	s.repo = repo
	s.commits = cs
	return s
}

// WithLocker makes Add acquire the repo-wide process lock around its
// SHARED-STORE phase only, instead of relying on the caller to hold it for the
// whole command. It is wired by the CLI commands that provision worktrees
// (`mgit work`, `mgit worktree add`), which detach their lifetime lock first;
// callers already inside a guarded operation (MCP/REST) must NOT wire it.
// Refs: MGIT-120, ADR-009
func (s *WorktreeService) WithLocker(g *lock.Guarder) *WorktreeService {
	s.locker = g
	return s
}

// Add creates a new worktree bound to a task, auto-creating the task branch if
// it doesn't exist.
//
// LOCK BOUNDARY (MGIT-120). Add runs in three phases, and only the claim needs
// the repo-wide exclusive lock:
//
//  0. PREPARE (unlocked): for a new task, read git's committed tree and write
//     its objects, which nothing refers to yet (prepare).
//  1. CLAIM (locked): resync the base, resolve/create the task branch, and
//     register the worktree. Every step here mutates state SHARED by all
//     worktrees — the base branch, the refs, the registry — so it must be
//     serialized against other processes.
//  2. MATERIALIZE (unlocked): write the branch tree and the marker into the
//     new worktree's own path. Nothing here is shared: the claim already made
//     this process the exclusive owner of the path, task and branch (the
//     registry's UNIQUE constraints refuse any second claimant), and the
//     objects being read are reachable from the branch ref the claim created,
//     so a concurrent gc cannot collect them. Holding the lock across this
//     phase bought no safety and cost every other agent a 30-second wait.
//
// A failed materialization releases the claim, so a race loser and a failed
// provision both leave the registry as they found it.
// Refs: FR-16.1, FR-16.2, MGIT-120
func (s *WorktreeService) Add(ctx context.Context, opts model.WorktreeAddOptions) (*model.WorktreeInfo, error) {
	if err := opts.Validate(); err != nil {
		return nil, fmt.Errorf("worktree add: %w", err)
	}

	// Derive branch name from task if not provided
	branchName := opts.Branch
	if branchName == "" {
		branchName = "task/" + opts.TaskID
	}

	prepared, err := s.prepare(ctx, opts, branchName)
	if err != nil {
		return nil, fmt.Errorf("worktree add: %w", err)
	}
	wt, err := s.claim(ctx, opts, branchName, prepared)
	if err != nil {
		return nil, err
	}
	if err := s.materialize(ctx, wt); err != nil {
		_ = s.guard(func() error { return s.indexStore.DeleteWorktree(ctx, wt.Path) })
		return nil, err
	}
	return wt, nil
}

// prepare does a new task's fork-base file work before the lock is asked for,
// so concurrent calls do not queue behind each other's reading and writing. It
// returns nil when the call will not fork from git's committed tree. Its look at
// the branch is unlocked and only saves work: claim decides again under the
// lock, and prepares there if this did not. Refs: MGIT-120, MGIT-283
func (s *WorktreeService) prepare(ctx context.Context, opts model.WorktreeAddOptions,
	branchName string) (*preparedForkBase, error) {
	if s.sync == nil || opts.Base != "" || opts.IncludeUncommitted ||
		branchName != model.TaskBranchName(opts.TaskID) {
		return nil, nil
	}
	if _, err := s.branch.GetBranch(ctx, branchName); err == nil {
		return nil, nil
	}
	prepared, err := s.sync.prepareForkBase(ctx)
	if err != nil {
		return nil, fmt.Errorf("fork base: %w", err)
	}
	return prepared, nil
}

// claim is Add's locked phase: it advances the shared base, pins the task's
// fork-base, and registers the worktree. The registry insert is the moment the
// worktree's path, task and branch become this process's exclusively — the
// UNIQUE constraints make it the single point where a concurrent race is
// decided, so it is the last thing the lock has to cover.
// Refs: FR-16, MGIT-120
func (s *WorktreeService) claim(ctx context.Context, opts model.WorktreeAddOptions,
	branchName string, prepared *preparedForkBase) (*model.WorktreeInfo, error) {
	var wt *model.WorktreeInfo
	err := s.guard(func() error {
		// Resolve+pin the fork-base so a later base resync cannot shift it. A
		// NEW task forks from git's committed tree unless the caller opts into
		// capturing uncommitted state (MGIT-283, ADR-008 §2 as amended).
		if path, err := filepath.Abs(opts.Path); err == nil {
			if parent, e := filepath.EvalSymlinks(filepath.Dir(path)); e == nil {
				path = filepath.Join(parent, filepath.Base(path))
			}
			reservation, e := s.indexStore.PendingWorktree(ctx, path, opts.TaskID, branchName)
			if e != nil {
				return e
			}
			if reservation != nil {
				return fmt.Errorf("worktree publication pending for task %s", reservation.Task)
			}
		}
		var report forkReport
		forkBase, err := s.resolveForkBase(ctx, opts, branchName, prepared, &report)
		if err != nil {
			return fmt.Errorf("worktree add: %w", err)
		}
		wt = &model.WorktreeInfo{
			Path:                opts.Path,
			Name:                model.DeriveNameFromPath(opts.Path),
			Branch:              branchName,
			TaskID:              opts.TaskID,
			AgentID:             opts.AgentID,
			ForkBase:            forkBase,
			CreatedAt:           s.clock(),
			UncommittedPaths:    report.paths,
			UncommittedIncluded: report.included,
			SkippedNestedStores: report.skipped,
		}
		// Register in SQLite (UNIQUE constraints enforce isolation) BEFORE touching
		// disk, so a duplicate path/task/branch is rejected without materializing
		// anything.
		if err := s.indexStore.InsertWorktree(ctx, wt); err != nil {
			return fmt.Errorf("worktree add: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return wt, nil
}

// materialize is Add's unlocked phase: it writes the linked-worktree marker and
// the claimed branch's tree under the worktree's own path. The marker is what
// makes `mgit` run from inside the worktree bind to the shared parent store on
// this branch and compute diff/squash against the pinned base (ADR-007,
// ADR-008).
//
// The marker is written FIRST, before any content. Since this phase runs
// unlocked, a peer's `mgit work` may fingerprint the project while this
// worktree is still filling up; the marker (and the `.mgit` directory it lives
// in) is what tells that walk this subtree is another worktree and not project
// content to absorb into the shared base. Refs: MGIT-17, MGIT-120
func (s *WorktreeService) materialize(ctx context.Context, wt *model.WorktreeInfo) error {
	if err := s.worktree.WriteWorktreeMarkerWithBase(wt.Path, wt.Branch, wt.TaskID, wt.ForkBase); err != nil {
		return fmt.Errorf("worktree add: write marker: %w", err)
	}
	if err := s.worktree.MaterializeBranchTo(ctx, wt.Branch, wt.Path); err != nil {
		return fmt.Errorf("worktree add: materialize source: %w", err)
	}
	return nil
}

// guard runs fn under the repo-wide process lock when a locker is wired, and
// directly otherwise. A nil locker means the caller already holds the lock for
// its whole operation — re-acquiring it in-process would deadlock on our own
// flock. Refs: MGIT-120, ADR-009
func (s *WorktreeService) guard(fn func() error) error {
	if s.locker == nil {
		return fn()
	}
	return s.locker.Guard(fn)
}

// resolveForkBase returns the commit the task branch is/forked at, creating
// the branch at that pinned base when it does not yet exist. With --base, the
// branch is pinned to the resolved ref. Without it, a NEW branch forks from
// git's committed tree (prepared before the lock), or with IncludeUncommitted from
// the checkout's captured working state; report names the uncommitted paths
// either way (MGIT-283). An existing branch keeps the fork-base it already has
// (existingForkBase). Refs: MGIT-35, MGIT-275, MGIT-283, ADR-008 §2,§4
func (s *WorktreeService) resolveForkBase(ctx context.Context, opts model.WorktreeAddOptions,
	branchName string, prepared *preparedForkBase, report *forkReport) (string, error) {
	if existing, err := s.branch.GetBranch(ctx, branchName); err == nil {
		// Re-provisioning a task whose branch ends at a retained guest commit
		// would put those bytes on the host disk. Refs: MGIT-323.3
		if err := requireDeliverableHistory(ctx, s.indexStore, s.commits, existing.HeadCommit); err != nil {
			return "", fmt.Errorf("worktree for %s: branch %s ends at a retained guest commit: %w; its host worktree cannot be re-created until that commit is delivered", opts.TaskID, branchName, err)
		}
		return s.existingForkBase(ctx, opts, branchName, existing.HeadCommit)
	}
	// A branch that does not exist can only be created under the task's own
	// name: the branch service always names it task/<id>. Creating that and then
	// registering the worktree under the requested name left an orphan branch
	// and a failed materialize, so a different name is refused up front, before
	// anything exists. Refs: MGIT-127
	if want := model.TaskBranchName(opts.TaskID); branchName != want {
		return "", fmt.Errorf("%w: branch %q does not exist, and mgit can create a task's branch only as %q; "+
			"rerun without --branch, or with --branch %s", model.ErrBranchNotFound, branchName, want, want)
	}
	if opts.Base != "" {
		return s.createBranchAtBase(ctx, opts.TaskID, opts.Base)
	}
	if s.sync == nil {
		return s.branchAtHead(ctx, opts.TaskID)
	}
	if opts.IncludeUncommitted {
		return s.forkWithUncommitted(ctx, opts.TaskID, report)
	}
	if prepared == nil { // the branch went away after the unlocked look
		var err error
		if prepared, err = s.sync.prepareForkBase(ctx); err != nil {
			return "", fmt.Errorf("fork base: %w", err)
		}
	}
	base, uncommitted, skipped, ok, err := s.sync.finishForkBase(prepared)
	if err != nil {
		return "", fmt.Errorf("fork base: %w", err)
	}
	if !ok { // no git commit to build from: the mgit base is the base
		return s.branchAtHead(ctx, opts.TaskID)
	}
	report.paths, report.skipped = uncommitted, skipped
	br, err := s.branch.CreateBranchAt(ctx, opts.TaskID, base)
	if err != nil {
		return "", fmt.Errorf("create branch at fork base: %w", err)
	}
	return br.HeadCommit, nil
}

// forkReport is what creating a NEW task's base found uncommitted in the
// checkout, and whether it was captured. Refs: MGIT-283
type forkReport struct {
	paths    []string
	included bool
	skipped  []string
}

// forkWithUncommitted is the opt-in of ADR-008 §2 as amended: the checkout's
// uncommitted state is captured into the base (the absorbing resync), and
// every captured path is reported first. Refs: MGIT-283, MGIT-123
func (s *WorktreeService) forkWithUncommitted(ctx context.Context, taskID string, report *forkReport) (string, error) {
	paths, err := s.sync.UncommittedNow(ctx)
	if err != nil {
		return "", fmt.Errorf("fork base: %w", err)
	}
	report.paths, report.included = paths, true
	if err := s.sync.EnsureSyncedForNewWorktree(ctx); err != nil {
		return "", fmt.Errorf("auto-resync base: %w", err)
	}
	return s.branchAtHead(ctx, taskID)
}

// branchAtHead creates the task branch at the current base head.
func (s *WorktreeService) branchAtHead(ctx context.Context, taskID string) (string, error) {
	br, err := s.branch.CreateBranch(ctx, taskID)
	if err != nil {
		return "", fmt.Errorf("create branch: %w", err)
	}
	return br.HeadCommit, nil
}

// existingForkBase is the fork-base of a task branch that already exists — a
// worktree re-added for a task whose earlier worktree was removed or lost.
//
// It is the base the task's FIRST micro-commit was made on: the same commit
// diff and squash compute the task's net change against (assertPinnedForkBase).
// Pinning the branch's TIP instead, as this did until MGIT-275, pinned one of
// the task's own commits once it had any, and every later diff, export and
// listing failed "pinned fork-base != computed base". A branch with no task
// commits yet still sits at its fork-base, so its tip is the answer.
//
// An explicit --base cannot move an existing branch's history: it is accepted
// when it names that same fork-base, and refused otherwise, naming the
// fork-base the branch has. Refs: MGIT-275, MGIT-35, ADR-008 §4
func (s *WorktreeService) existingForkBase(ctx context.Context, opts model.WorktreeAddOptions,
	branchName, tip string) (string, error) {
	if s.commits == nil {
		if opts.Base != "" {
			return "", fmt.Errorf("--base requires sync wiring")
		}
		return tip, nil // no commit store to read history from: the pre-MGIT-35 behavior
	}
	base := tip
	records, err := s.indexStore.GetContentCommits(ctx, opts.TaskID)
	if err != nil {
		return "", fmt.Errorf("read task %s commits: %w", opts.TaskID, err)
	}
	if len(records) > 0 {
		first, err := s.commits.GetCommit(ctx, records[0].CommitHash)
		if err != nil {
			return "", fmt.Errorf("read task %s first commit: %w", opts.TaskID, err)
		}
		if first.ParentID != "" {
			base = first.ParentID
		}
	}
	if opts.Base == "" {
		return base, nil
	}
	want, err := s.resolveBaseCommit(ctx, opts.Base)
	if err != nil {
		return "", err
	}
	if want != base {
		return "", fmt.Errorf("%w: --base %s is %s, but task branch %s forked at %s and keeps it; "+
			"re-add without --base, or with --base %s", model.ErrInvalidCommit,
			opts.Base, short(want), branchName, short(base), base)
	}
	return base, nil
}

// createBranchAtBase resolves the explicit --base ref to a concrete commit and
// forks the task branch there, pinning it. Refs: MGIT-35, ADR-008 §4
func (s *WorktreeService) createBranchAtBase(ctx context.Context, taskID, baseRef string) (string, error) {
	if s.commits == nil {
		return "", fmt.Errorf("--base requires sync wiring")
	}
	commit, err := s.resolveBaseCommit(ctx, baseRef)
	if err != nil {
		return "", err
	}
	br, err := s.branch.CreateBranchAt(ctx, taskID, commit)
	if err != nil {
		return "", fmt.Errorf("create branch at base: %w", err)
	}
	return br.HeadCommit, nil
}

// resolveBaseCommit resolves an `mgit work --base <ref>` argument to a concrete
// mgit commit id. It accepts (in order) an mgit commit hash (full/abbreviated
// hex), the literal "HEAD", or an mgit branch name (e.g. "main", "task/X"), so
// the natural `--base main` works rather than requiring a raw SHA. Refs that
// exist only in the project's git (e.g. a git tag) are out of scope for v1 — a
// documented follow-up. Refs: MGIT-35, ADR-008 §4
func (s *WorktreeService) resolveBaseCommit(ctx context.Context, baseRef string) (string, error) {
	hash, err := s.resolveBaseRef(ctx, baseRef)
	if err != nil {
		return "", err
	}
	// A retained guest commit that was never delivered is not a base.
	// Refs: MGIT-323.2
	if err := requireDeliverableHistory(ctx, s.indexStore, s.commits, hash); err != nil {
		return "", fmt.Errorf("--base %s: %w; choose a delivered base: HEAD, a host branch or a delivered task commit", baseRef, err)
	}
	return hash, nil
}

func (s *WorktreeService) resolveBaseRef(ctx context.Context, baseRef string) (string, error) {
	if baseRef == "HEAD" {
		head, err := s.repo.Head()
		if err != nil {
			return "", fmt.Errorf("resolve --base HEAD: %w", err)
		}
		return head, nil
	}
	if c, err := s.commits.GetCommit(ctx, baseRef); err == nil {
		return c.CommitID, nil
	}
	if br, err := s.branch.GetBranch(ctx, baseRef); err == nil && br.HeadCommit != "" {
		return br.HeadCommit, nil
	}
	return "", fmt.Errorf("resolve --base %q: not a known mgit commit, branch, or HEAD", baseRef)
}

// ByTask returns the worktree bound to a task. It is the route for callers
// (the CLI) that need the worktree's registered facts, such as the agent it was
// made for, without reaching into the index store. ErrWorktreeNotFound means no
// worktree is bound to the task; any other failure is returned as itself
// (MGIT-116). Refs: MGIT-117, FR-16
func (s *WorktreeService) ByTask(ctx context.Context, taskID string) (*model.WorktreeInfo, error) {
	return s.indexStore.GetWorktreeByTask(ctx, taskID)
}

// List returns every registered worktree, each marked Prunable when its
// directory no longer exists. Refs: FR-16, MGIT-194
func (s *WorktreeService) List(ctx context.Context) ([]model.WorktreeInfo, error) {
	wts, err := s.indexStore.ListWorktrees(ctx)
	if err != nil {
		return nil, err
	}
	// Each row is marked prunable by the one test Prune applies, so the
	// listing and the prune agree by construction. Refs: MGIT-194
	for i := range wts {
		wts[i].Prunable = pathMissing(wts[i].Path)
	}
	return wts, nil
}

// pathMissing is the single place "the worktree directory is gone" is
// decided: an absent path, not an unreadable one — a permission error is
// not a reason to prune. Refs: MGIT-194
func pathMissing(path string) bool {
	_, err := os.Stat(path)
	return err != nil && os.IsNotExist(err)
}

// Remove deletes a worktree registration.
// Refs: FR-16
func (s *WorktreeService) Remove(ctx context.Context, path string, _ bool) error {
	return s.indexStore.DeleteWorktree(ctx, path)
}

// Resolve looks up a worktree by path.
// Refs: FR-16
func (s *WorktreeService) Resolve(ctx context.Context, path string) (*model.WorktreeInfo, error) {
	return s.indexStore.GetWorktree(ctx, path)
}

// Prune removes worktree registrations that are stale. A worktree is
// considered stale when:
//   - its filesystem path no longer exists, OR
//   - its created_at is older than `staleAfter` (when staleAfter > 0).
//
// When dryRun is true, the matching paths are returned without being
// deleted from the registry.
// Refs: FR-16, MGIT-8.2.2
func (s *WorktreeService) Prune(ctx context.Context, dryRun bool, staleAfter time.Duration) ([]string, error) {
	all, err := s.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("worktree prune: list: %w", err)
	}

	now := s.clock()
	var stale []string
	for _, wt := range all {
		isStale := wt.Prunable // List already applied pathMissing
		if !isStale && staleAfter > 0 && !wt.CreatedAt.IsZero() {
			if now.Sub(wt.CreatedAt) > staleAfter {
				isStale = true
			}
		}
		if isStale {
			stale = append(stale, wt.Path)
		}
	}

	if dryRun {
		return stale, nil
	}

	for _, path := range stale {
		if err := s.indexStore.DeleteWorktree(ctx, path); err != nil {
			return nil, fmt.Errorf("worktree prune: delete %s: %w", path, err)
		}
	}
	return stale, nil
}
