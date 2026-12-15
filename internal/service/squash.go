package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hyper-swe/mgit/internal/model"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
	"github.com/hyper-swe/mgit/internal/store/index"
)

// SquashRequest holds parameters for squashing task commits.
// Refs: FR-7
type SquashRequest struct {
	TaskID  string `json:"task_id"`
	Message string `json:"message,omitempty"`
	DryRun  bool   `json:"dry_run,omitempty"`
}

// SquashService consolidates micro-commits for a task into a single commit.
// Refs: FR-7, MGIT-3.1.2
type SquashService struct {
	commitStore *gitstore.CommitStore
	indexStore  *index.Store
	repo        *gitstore.Repository
	audit       *AuditService
	// patchAuthor names the person an exported patch is authored by; nil
	// means no identity is known, and exporting a patch is refused.
	patchAuthor func() (gitstore.AuthorIdentity, error)
}

// NewSquashService creates a SquashService with injected dependencies.
func NewSquashService(repo *gitstore.Repository, cs *gitstore.CommitStore, idx *index.Store) *SquashService {
	return &SquashService{
		commitStore: cs,
		indexStore:  idx,
		repo:        repo,
	}
}

// WithPatchAuthor injects how an exported patch's author is found. The CLI
// resolves the exporter's git identity; tests inject their own, so no test
// reads the machine's git config. Refs: MGIT-237
func (s *SquashService) WithPatchAuthor(fn func() (gitstore.AuthorIdentity, error)) *SquashService {
	s.patchAuthor = fn
	return s
}

// PatchAuthor returns the identity an exported patch is authored by, or
// model.ErrNoPatchIdentity when none is known. The CLI asks before a squash
// --to-git, so a refusal comes before the squash commit is made.
// Refs: MGIT-237
func (s *SquashService) PatchAuthor() (gitstore.AuthorIdentity, error) {
	if s.patchAuthor == nil {
		return gitstore.AuthorIdentity{}, fmt.Errorf("%w: no identity source is wired", model.ErrNoPatchIdentity)
	}
	return s.patchAuthor()
}

// WithAudit attaches an AuditService so successful squashes are recorded in the
// append-only audit trail surfaced by `mgit audit`. Returns the receiver for
// fluent wiring. If unset, squashes proceed without an audit entry.
// Refs: FR-12, MGIT-20
func (s *SquashService) WithAudit(a *AuditService) *SquashService {
	s.audit = a
	return s
}

// SquashTask consolidates a task's micro-commits into a single squash commit
// capturing only that task's net changes, placed on a dedicated task/<ID>
// branch parented off the task's base. It does NOT advance the integration
// branch and does NOT remove the originals: per the append-only law (FR-12)
// the micro-commits remain the audit trail and the squash is the task's clean,
// exportable deliverable (consumable via GitFormatPatch / `git am`). The
// squash is indexed and audited like any commit. Refs: FR-7, FR-12, MGIT-22
func (s *SquashService) SquashTask(ctx context.Context, req SquashRequest) (*model.Commit, error) {
	// A squash writes the named task's branch, so a bound worktree may squash
	// its own task only. PreviewGitPatch writes nothing and stays open.
	// Refs: MGIT-177.4
	if _, err := taskForWrite(s.repo, req.TaskID); err != nil {
		return nil, fmt.Errorf("squash task: %w", err)
	}
	plan, err := s.planSquash(ctx, req)
	if err != nil {
		return nil, err
	}
	taskID, err := model.ParseTaskID(req.TaskID)
	if err != nil {
		return nil, fmt.Errorf("squash task: %w", err)
	}

	if req.DryRun {
		// Return what would be created without making changes.
		return &model.Commit{
			TaskID:       taskID,
			Message:      plan.message,
			SquashedFrom: plan.provenance,
			FileDiffs:    plan.diffs,
			CommitType:   model.CommitTypeSquash,
		}, nil
	}

	squashCommit := &model.Commit{
		TaskID:       taskID,
		AgentID:      "mgit-squash",
		Message:      plan.message,
		SquashedFrom: plan.provenance,
		FileDiffs:    plan.diffs,
		CommitType:   model.CommitTypeSquash,
		CreatedBy:    "mgit-squash",
		Branch:       "task/" + req.TaskID,
	}

	// The squash captures only this task's net changes on a dedicated task
	// branch, parented off the task's base — it never advances the integration
	// branch and never removes the originals (append-only, FR-12). MGIT-22.
	hash, err := s.commitStore.CreateSquashCommit(ctx, gitstore.SquashCommitParams{
		Commit:      squashCommit,
		TaskCommits: plan.hashes,
		Branch:      squashCommit.Branch,
	})
	if err != nil {
		return nil, fmt.Errorf("squash task %s: create squash commit: %w", req.TaskID, err)
	}
	// Bind the created commit's identity so GitFormatPatch can compute the net
	// base->squash tree diff for the git-am-compatible export. Refs: MGIT-33
	squashCommit.CommitID = hash
	squashCommit.ParentID = plan.base

	// Index the squash commit
	raw, err := s.indexStore.GetTaskCommits(ctx, req.TaskID)
	if err != nil {
		return nil, fmt.Errorf("squash ledger position: %w", err)
	}
	position := len(raw)
	err = s.indexStore.AppendTaskCommit(ctx, index.TaskCommitInsert{
		TaskID: req.TaskID, CommitHash: hash, AgentID: "mgit-squash", Position: position, Origin: index.OriginHost,
		ContentHash: squashCommit.ContentHash, ContentHashVersion: squashCommit.ContentHashVersion,
		HashedDiffs: squashCommit.HashedFileDiffs(),
	})
	if err != nil {
		return nil, fmt.Errorf("squash task %s: index squash commit: %w", req.TaskID, err)
	}

	// Record the operation in the append-only audit trail (MGIT-20).
	if err := s.logAudit(squashCommit, req.TaskID, len(plan.hashes)); err != nil {
		return nil, fmt.Errorf("squash task %s: audit: %w", req.TaskID, err)
	}

	return squashCommit, nil
}

// squashPlan is the read-only groundwork shared by squashing a task and by
// previewing its patch: the task's micro-commit hashes in position order, their
// merged file diffs, the base they fork from, and the squash message. Computing
// it once, for both verbs, is what keeps `mgit squash --to-git` and
// `mgit export --format git` describing the same change. Refs: FR-7, MGIT-112
type squashPlan struct {
	hashes  []string
	diffs   []model.FileDiff
	base    string
	message string
	// provenance is the micro-commit list. It rides BELOW the `---` separator
	// rather than in message, so a caller's bytes stay their own. Refs: MGIT-106
	provenance []string
}

// planSquash gathers a task's commits, merges their diffs, verifies the pinned
// fork base and builds the squash message — without creating anything.
// Refs: FR-7, MGIT-22, MGIT-112
func (s *SquashService) planSquash(ctx context.Context, req SquashRequest) (*squashPlan, error) {
	records, err := s.indexStore.GetContentCommits(ctx, req.TaskID)
	if err != nil {
		return nil, fmt.Errorf("squash task %s: get commits: %w", req.TaskID, err)
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("squash task %s: %w", req.TaskID, model.ErrTaskNotFound)
	}

	// Merge all file diffs from individual commits. base is the task's base
	// (the first micro-commit's parent) — the "from" side of the net export diff.
	plan := &squashPlan{hashes: make([]string, len(records))}
	var allDiffs []model.FileDiff
	var summaries []string
	for i, rec := range records {
		c, getErr := s.commitStore.GetCommit(ctx, rec.CommitHash)
		if getErr != nil {
			return nil, fmt.Errorf("squash task %s: get commit %s: %w", req.TaskID, rec.CommitHash, getErr)
		}
		if i == 0 {
			plan.base = c.ParentID
		}
		plan.hashes[i] = rec.CommitHash
		allDiffs = append(allDiffs, c.FileDiffs...)
		// The summary may leave the store (--to-git, export), so it carries what
		// was written, not mgit's own task tag. Refs: MGIT-228
		summaries = append(summaries, fmt.Sprintf("- %s: %s", c.ShortID(), squashSummaryText(c, rec.AgentID, rec.Position)))
	}

	// ADR-008 §4: a task's net change is computed against its PINNED fork-base.
	// Enforce that the computed base still matches the pin — fail loud if a base
	// move or retarget ever shifted it, rather than export a corrupt patch.
	if err := assertPinnedForkBase(ctx, s.indexStore, req.TaskID, plan.base); err != nil {
		return nil, fmt.Errorf("squash task %s: %w", req.TaskID, err)
	}

	// Merge diffs: last write wins per path.
	plan.diffs = mergeDiffs(allDiffs)

	// A caller-supplied message is recorded VERBATIM. Appending mgit's own
	// micro-commit summary to it would make the record say something the caller
	// did not write, which is the defect class MGIT-105/106 exist to close — and
	// the squash message is the one message that leaves this store for the
	// user's real git via --to-git, so `squash -F file` must land those bytes
	// and no others. The summary is provenance for the message mgit generates
	// itself, where nothing was supplied to contradict. Refs: FR-7, MGIT-106
	plan.provenance = summaries
	if req.Message != "" {
		plan.message = req.Message
		return plan, nil
	}
	plan.message = fmt.Sprintf("[%s] Squashed from %d micro-commits", req.TaskID, len(records))
	if len(summaries) > 0 {
		plan.message = plan.message + "\n\n" + strings.Join(summaries, "\n")
	}
	return plan, nil
}

// squashSummaryText is what the generated squash message says about one step.
// A rollback is named by its place in the task and nothing else: the reason
// given to `mgit rollback` stays in the revert commit and the audit trail, and
// never reaches the user's git through --to-git or `export --format git`.
// position is the step's place in the task's ledger, counted from 0, the number
// the history export gives the same step; a step retained but not delivered
// still holds its place.
func squashSummaryText(c *model.Commit, ledgerAgent string, position int) string {
	// The git object does not keep the commit type, so the ledger's record of
	// who made the step is what says it is a rollback.
	if ledgerAgent == rollbackAgentID {
		return fmt.Sprintf("rolled back step %d", position)
	}
	return withoutTaskTag(c.Message)
}

// logAudit appends a SQUASH entry to the audit trail. No-op when no
// AuditService is wired. Refs: FR-12, MGIT-20
func (s *SquashService) logAudit(c *model.Commit, taskID string, n int) error {
	if s.audit == nil {
		return nil
	}
	return s.audit.LogOperation(AuditEntry{
		Operation: AuditSquash,
		AgentID:   c.AgentID,
		TaskID:    taskID,
		CommitID:  c.CommitID,
		Details:   fmt.Sprintf("squashed %d commits", n),
	})
}

// mboxHeader renders the git format-patch mbox preamble (From/From:/Date/
// Subject + optional body + the "---" separator) used by
// GitFormatPatch. The subject is prefixed with [squashed] per FR-7. Refs: FR-7
func (s *SquashService) mboxHeader(c *model.Commit, author gitstore.AuthorIdentity) string {
	subject, body := splitMessage(c.Message)
	if !strings.HasPrefix(subject, "[squashed]") {
		subject = "[squashed] " + subject
	}
	createdAt := c.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	hash := c.CommitID
	if hash == "" {
		hash = c.ContentHash
	}
	var b strings.Builder
	fmt.Fprintf(&b, "From %s %s\n", hash, createdAt.UTC().Format("Mon Jan 2 15:04:05 2006"))
	// The exporter, never mgit: git am records this line as the commit's
	// author. The squash commit in mgit's own store keeps its internal
	// author. Refs: MGIT-237
	if author.Name != "" || author.Email != "" {
		// A read-only patch with no identity configured names no author: git
		// apply needs none, and git am asks for one rather than recording an
		// invented one (MGIT-237, option C).
		fmt.Fprintf(&b, "From: %s <%s>\n", author.Name, author.Email)
	}
	fmt.Fprintf(&b, "Date: %s\n", createdAt.UTC().Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Subject: [PATCH] %s\n\n", subject)
	if body != "" {
		b.WriteString(body)
		if !strings.HasSuffix(body, "\n") {
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("---\n")
	// Provenance rides BELOW the separator, which is git's own seam: `git am`
	// and `git apply` discard everything between `---` and the first `diff
	// --git`, so these lines never enter the recorded commit message, while a
	// human reading the patch still sees what the squash absorbed. That is what
	// lets a caller-supplied message stay byte-identical (MGIT-106) WITHOUT
	// costing the reviewer in their own git the record of what was collapsed --
	// a single opaque patch is the opposite of a receipt. Refs: FR-7, MGIT-106
	if len(c.SquashedFrom) > 0 {
		fmt.Fprintf(&b, "Squashed from %d micro-commits:\n", len(c.SquashedFrom))
		for _, line := range c.SquashedFrom {
			fmt.Fprintf(&b, "%s\n", line)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// GitFormatPatch renders a squash commit as a git format-patch whose body is
// produced by go-git's own unified-diff encoder (DiffStore.PatchBetween) — so
// it is git-am/git-apply compatible with real content, the working mgit->git
// delivery bridge. This computes the real net tree diff
// from the squash commit's parent (the task base) to the squash commit, so
// c.CommitID must be set (SquashTask sets it). Refs: FR-7, MGIT-33
func (s *SquashService) GitFormatPatch(ctx context.Context, c *model.Commit) (string, error) {
	if c == nil {
		return "", nil
	}
	author, err := s.PatchAuthor()
	if err != nil {
		return "", err
	}
	body, err := gitstore.NewDiffStore(s.repo).PatchBetween(ctx, c.ParentID, c.CommitID)
	if err != nil {
		return "", fmt.Errorf("squash git patch: %w", err)
	}
	return s.mboxHeader(c, author) + body + "-- \nmgit\n", nil
}

// PatchHasHunks reports whether a git format-patch carries at least one file
// diff. A squash of empty commits still renders a well-formed mbox that
// `git apply` accepts, so the land step reports success and lands nothing —
// the MGIT-77 failure one layer below commit. Callers exporting a patch use
// this to warn instead of silently succeeding.
//
// It looks for the `diff --git` header go-git's unified encoder emits for every
// changed path. The check is deliberately conservative: a commit message that
// merely mentions the string reads as "has hunks", which at worst suppresses a
// warning — never the reverse. Refs: FR-7, MGIT-77
func PatchHasHunks(patch string) bool {
	return strings.Contains(patch, "diff --git ")
}

// splitMessage splits a commit message into its first-line subject and body.
func splitMessage(msg string) (subject, body string) {
	idx := strings.Index(msg, "\n")
	if idx < 0 {
		return strings.TrimSpace(msg), ""
	}
	return strings.TrimSpace(msg[:idx]), strings.TrimLeft(msg[idx+1:], "\n")
}

// mergeDiffs consolidates file diffs, keeping the last operation per path.
func mergeDiffs(diffs []model.FileDiff) []model.FileDiff {
	seen := make(map[string]model.FileDiff)
	var order []string

	for _, d := range diffs {
		if _, exists := seen[d.Path]; !exists {
			order = append(order, d.Path)
		}
		seen[d.Path] = d
	}

	merged := make([]model.FileDiff, 0, len(order))
	for _, path := range order {
		merged = append(merged, seen[path])
	}
	return merged
}
