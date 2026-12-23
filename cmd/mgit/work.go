package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/hyper-swe/mgit/internal/agentadapter"
	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/service"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
)

// DESIGN: `mgit work` is delivered as a NEW first-class porcelain command
// rather than overloading `mgit worktree add`. `worktree add` is plumbing
// that mirrors `git worktree add`; "start an agent on a task" is a distinct,
// higher-level intent (create+bind the mgit worktree, write the FULL agent
// wiring including the CLAUDE.md sandbox-env block, and optionally launch the
// task sandbox). Keeping it separate leaves the plumbing command clean and
// gives agents one obvious entry point that closes dogfood gap #5: one task
// <-> one mgit worktree <-> one agent, commits auto-tagged (FR-16).
// Refs: MGIT-34, MGIT-26, FR-16

// workOptions are the parsed `mgit work` inputs. Refs: MGIT-34
type workOptions struct {
	Path    string
	TaskID  string
	AgentID string
	Branch  string
	Base    string // --base: pin the task fork-base to an explicit ref (ADR-008 §4)
	// IncludeUncommitted captures the checkout's uncommitted state into the
	// NEW task's base; by default the base is git's committed tree. MGIT-283
	IncludeUncommitted bool
	LaunchSandbox      bool     // --sandbox: also launch the bound task sandbox
	Image              string   // --image: digest-pinned image (sandbox leg only)
	Network            string   // --network: none | allowlist | open
	Allow              []string // --allow: allowlist entries (allowlist mode)
	// Agent declares WHICH harness will work in this worktree, so provisioning
	// can state that family's routing tier as a single verdict instead of a
	// matrix the operator has to interpret. Empty means "unknown — report all".
	// Refs: MGIT-149
	Agent string
	// RequireRouting turns the advisory verdict from a warning into a refusal,
	// for an operator who needs containment to be a guarantee rather than an
	// instruction. Off by default: see workRoutingVerdict. Refs: MGIT-149
	RequireRouting bool
	// Resources are the per-sandbox caps this task's guest is launched with
	// (--cpus/--memory-mb/--disk-quota-mb; zero = host policy default). They
	// belong here and not only on `sandbox launch` because `work --sandbox`
	// is how agents are STARTED on a task: a flag only the lower-level verb
	// carried would never reach the lane that needs it. Refs: R-H212
	Resources resourceFlags
}

// workDeps are the injected collaborators of workSetup, so the host-side
// orchestration is unit-testable without a real repo, daemon, or KVM.
// Refs: MGIT-34
type workDeps struct {
	addWorktree   func(ctx context.Context, opts model.WorktreeAddOptions) (*model.WorktreeInfo, error)
	writeAdapters func(warn io.Writer, worktreePath string, contained bool) (wired bool)
	upsertEnvDoc  func(worktreePath string, c agentadapter.Containment) error
	// recordGenerated records, under the worktree's own .mgit/, the files mgit
	// generated into it, so a bulk stage cannot sweep mgit's scaffolding into
	// the task branch and the landed patch. Refs: MGIT-80
	recordGenerated func(worktreeRoot string, rels []string) error
	connect         connectFunc
	mgitBinForDocs  string
	// stderr takes warnings that must stay off stdout, such as a stale
	// guest base (MGIT-224); nil means the process's own stderr.
	stderr io.Writer
}

// warnings is where a warning goes: deps.stderr, else the process stderr.
func (d workDeps) warnings() io.Writer {
	if d.stderr != nil {
		return d.stderr
	}
	return os.Stderr
}

// newWorkCmd builds `mgit work` around an injected runner so the CLI parsing
// and required-flag validation are testable without opening a real app.
// Refs: MGIT-34
func newWorkCmd(run func(ctx context.Context, app *App, opts workOptions) error) *cobra.Command {
	var opts workOptions
	cmd := &cobra.Command{
		Use:   "work [path]",
		Short: "Start an agent on a task inside an mgit-managed worktree",
		Long: "Provisions an mgit worktree bound to the task (FR-16), wires the " +
			"agent-integration files (CLAUDE.md + .claude/settings.json) so the " +
			"agent's shell routes through `mgit run` into the task sandbox, and " +
			"optionally (--sandbox) launches that sandbox. If the sandbox backend " +
			"is unavailable the worktree and wiring still succeed; only the " +
			"sandbox leg fails-closed (NFR-17.6).",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.TaskID == "" {
				return fmt.Errorf("--task-id is required")
			}
			opts.Path = args[0]
			app, err := openAppFromCwd()
			if err != nil {
				return err
			}
			defer app.Close()
			return run(cmd.Context(), app, opts)
		},
	}
	bindWorkFlags(cmd, &opts)
	return cmd
}

// bindWorkFlags registers the `mgit work` flags. Refs: MGIT-34
func bindWorkFlags(cmd *cobra.Command, opts *workOptions) {
	bindTaskIDFlag(cmd, &opts.TaskID, "task ID to bind the worktree to (required)")
	cmd.Flags().StringVar(&opts.AgentID, "agent-id", "", "agent ID recorded with the worktree")
	cmd.Flags().StringVar(&opts.Branch, "branch", "", "an existing branch to bind, or task/<task-id> (the default; the only branch mgit creates)")
	cmd.Flags().StringVar(&opts.Base, "base", "", "pin the task's fork-base to an explicit commit/ref (default: git's committed tree)")
	cmd.Flags().BoolVar(&opts.IncludeUncommitted, "include-uncommitted", false,
		"also capture this checkout's uncommitted and untracked files into a NEW task's base (each is named)")
	cmd.Flags().BoolVar(&opts.LaunchSandbox, "sandbox", false, "also launch the task's microVM sandbox (requires --image)")
	cmd.Flags().StringVar(&opts.Image, "image", "", "digest-pinned image <name>@sha256:<hex>; defaults to this repo's registered guest base")
	cmd.Flags().StringVar(&opts.Network, "network", model.NetworkModeNone, "sandbox network mode: none | allowlist | open")
	cmd.Flags().StringArrayVar(&opts.Allow, "allow", nil, "allowlist entry (repeatable; allowlist mode only)")
	cmd.Flags().StringVar(&opts.Agent, "agent", "",
		"agent family that will work here ("+strings.Join(agentadapter.FamilyIDs(), " | ")+"); reports that family's routing tier")
	cmd.Flags().BoolVar(&opts.RequireRouting, "require-routing", false,
		"refuse to provision if the --agent family's commands cannot be kept off the host, "+
			"and to launch if the agent wiring could not be written")
	bindResourceFlags(cmd, &opts.Resources)
}

// workCmd is the production `mgit work` command. Refs: MGIT-34
func workCmd() *cobra.Command {
	return newWorkCmd(runWork)
}

// runWork is the production runner: it wires the App's worktree service into
// workDeps and invokes the orchestrator. Refs: MGIT-34
func runWork(ctx context.Context, app *App, opts workOptions) error {
	// PER-OPERATION LOCKING (MGIT-120, ADR-009 amendment). `mgit work` is not a
	// short command: it materializes a worktree and, with --sandbox, waits on a
	// daemon that may be booting another agent's VM. Holding the repo-wide
	// exclusive lock for that whole lifetime made N concurrent provisions
	// serialize and then time out — the same starvation ADR-009 fixed for
	// `serve`, with the CLI as the offender. So the lifetime lock is released
	// here and re-acquired around the shared-store phase alone.
	wtSvc := service.NewWorktreeService(app.Index, app.Branch,
		gitstore.NewWorktreeStore(app.Repo), func() time.Time { return time.Now().UTC() }).
		WithSync(app.Sync, app.Repo, gitstore.NewCommitStore(app.Repo)).
		WithLocker(app.DetachLock())
	deps := workDeps{
		addWorktree:     wtSvc.Add,
		writeAdapters:   injectAgentAdapters,
		upsertEnvDoc:    upsertWorktreeEnvDoc,
		recordGenerated: gitstore.RecordGeneratedPaths,
		connect:         productionSandboxConnect,
		mgitBinForDocs:  currentMgitBin(),
	}
	_, err := workSetup(ctx, os.Stdout, deps, opts)
	return err
}

// workSetup runs the three independently fail-safe legs of the agent entry
// flow: (1) create+bind the mgit worktree (hard requirement — failure
// aborts); (2) write the agent-integration wiring (best-effort warn); (3)
// optionally launch the bound sandbox (gated, degrades gracefully). The
// returned WorktreeInfo is the created worktree; an error is returned when the
// worktree itself could not be provisioned, or when --require-routing was asked
// for and the wiring was not written. Refs: MGIT-34, FR-16
func workSetup(ctx context.Context, out io.Writer, deps workDeps, opts workOptions) (*model.WorktreeInfo, error) {
	// Routing flags are validated BEFORE anything is created: a refusal that
	// leaves a half-provisioned worktree behind is worse than no refusal.
	// Refs: MGIT-149
	fam, err := resolveRoutingFamily(opts)
	if err != nil {
		return nil, err
	}
	if opts.IncludeUncommitted && opts.Base != "" {
		return nil, fmt.Errorf("work: --include-uncommitted captures this checkout's state and --base names " +
			"another commit; pass one of them")
	}
	wt, err := deps.addWorktree(ctx, model.WorktreeAddOptions{
		Path: opts.Path, TaskID: opts.TaskID, AgentID: opts.AgentID, Branch: opts.Branch, Base: opts.Base,
		IncludeUncommitted: opts.IncludeUncommitted,
	})
	if err != nil {
		return nil, fmt.Errorf("work: create worktree: %w", err)
	}
	_, _ = fmt.Fprintf(out, "Created worktree %s -> task %s (branch %s)\n", wt.Path, wt.TaskID, wt.Branch)
	reportUncommitted(deps.warnings(), wt)
	reportSkippedStores(deps.warnings(), wt)

	// Containment posture for a freshly created worktree: nothing is bound yet,
	// so it is Pending when --sandbox was requested (we install fail-closed
	// routing and the launch leg below brings it up), else Open (honest-open;
	// no routing wiring, commands run on the host). The security invariant
	// (MGIT-47): fail-closed whenever containment was requested; honest-open only
	// when it was never requested.
	posture := agentadapter.ContainmentOpen
	if opts.LaunchSandbox {
		posture = agentadapter.ContainmentPending
	}
	contained := posture != agentadapter.ContainmentOpen

	routed := deps.writeAdapters(out, wt.Path, contained)
	wired := routed
	if envErr := deps.upsertEnvDoc(wt.Path, posture); envErr != nil {
		_, _ = fmt.Fprintf(out, "warning: could not write CLAUDE.md sandbox section (%v)\n", envErr)
		wired = false
	}
	recordGeneratedScaffolding(out, deps, wt.Path, contained)
	if wired {
		_, _ = fmt.Fprintf(out, "Wired agent routing (CLAUDE.md + .claude/settings.json -> mgit run)\n")
	}
	// One machine-parseable line stating containment status (MGIT-47).
	if contained && sandboxPlatformRefusal(sandboxHostOS) != nil {
		_, _ = fmt.Fprintln(out, "Containment: requested — sandbox unavailable on this platform; commands routed through `mgit run` fail closed")
	} else {
		_, _ = fmt.Fprintln(out, agentadapter.ContainmentStatusLine(posture))
	}

	// Containment status describes the GUEST. It says nothing about whether a
	// given agent can step around it, and printing it alone is what let an
	// advisory lane read exactly like an enforced one. Refs: MGIT-149
	if contained {
		reportRouting(out, fam, opts.Agent, routed)
	}
	if contained && opts.RequireRouting && !routed {
		return wt, fmt.Errorf("--require-routing: the agent wiring in %s was not all written (see the warnings above), "+
			"so no sandbox was started. Fix the cause, unregister the worktree with `mgit worktree remove %s` (its files stay), then try again", wt.Path, wt.Path)
	}

	if opts.LaunchSandbox {
		launchWorkSandbox(ctx, out, deps, opts, wt)
	} else {
		_, _ = fmt.Fprintf(out, "Sandbox not launched (run `mgit sandbox launch --task %s "+
			"--worktree %s --image <ref>` when ready, or pass --sandbox)\n", wt.TaskID, wt.Path)
	}
	return wt, nil
}

// recordGeneratedScaffolding records the agent files mgit just wrote into the
// worktree as mgit-generated, so `mgit add -A` / `mgit commit -a` never sweep
// them into the task branch and the patch that lands in the user's repository
// (MGIT-80). Only files actually present on disk are claimed, so a failed
// best-effort adapter write does not make a user's own later file of that name
// invisible to bulk staging.
//
// A recording failure does not abort — the worktree exists and is usable — but
// it is warned about WITH its consequence, because the exclusion is the whole
// point: without the record, mgit's scaffolding lands. Refs: MGIT-80
func recordGeneratedScaffolding(out io.Writer, deps workDeps, worktreePath string, contained bool) {
	if deps.recordGenerated == nil {
		return
	}
	generated := agentadapter.ExistingGeneratedFiles(worktreePath, contained)
	if err := deps.recordGenerated(worktreePath, generated); err != nil {
		_, _ = fmt.Fprintf(out, "warning: could not record mgit's generated agent files (%v); "+
			"they may be swept into commits by `mgit commit -a` — stage your work with "+
			"`mgit add <path>` instead until this is fixed\n", err)
	}
}

// launchWorkSandbox runs the optional sandbox-launch leg. It degrades
// gracefully: any failure (missing image, unavailable daemon/backend) is
// reported with a clear remedy and does NOT fail the worktree+wiring flow —
// the sandbox-routing leg simply fails-closed (NFR-17.6). On success the
// CLAUDE.md env block is regenerated to the live network posture (MGIT-11.11.2).
// Refs: MGIT-34, NFR-17.6
func launchWorkSandbox(ctx context.Context, out io.Writer, deps workDeps, opts workOptions, wt *model.WorktreeInfo) {
	if err := sandboxPlatformRefusal(sandboxHostOS); err != nil {
		_, _ = fmt.Fprintf(out, "sandbox not launched: %v\n", err)
		return
	}
	image := opts.Image
	if image == "" {
		// No --image means "this repo's base" — the digest is the base's, not
		// something the user should ever have to carry between commands.
		var err error
		if image, err = repoGuestBaseRef(out); err != nil {
			_, _ = fmt.Fprintf(out, "sandbox not launched: %v\n", err)
			return
		}
	}
	cl, err := deps.connect(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(out, "sandbox not launched (%v); the worktree and agent wiring are ready — "+
			"run `mgit sandbox launch --task-id %s --worktree %s --image %s%s` once the backend is available\n",
			err, wt.TaskID, wt.Path, image, opts.Resources.flagSuffix())
		return
	}
	launch := model.SandboxLaunchOptions{
		TaskID: wt.TaskID, WorktreePath: canonicalPath(wt.Path), ImageRef: image,
		Network: model.NetworkPolicy{Mode: opts.Network, Allowlist: opts.Allow},
	}
	// Declared caps (zero = host policy default), bounded daemon-side by the
	// per-sandbox maximum and refused rather than clamped. Refs: R-H212
	opts.Resources.apply(&launch)
	info, err := cl.Launch(ctx, launch)
	if err != nil {
		_, _ = fmt.Fprintf(out, "sandbox not launched (%v); run `mgit sandbox launch --task-id %s "+
			"--worktree %s --image %s%s` to retry\n", err, wt.TaskID, wt.Path, image, opts.Resources.flagSuffix())
		return
	}
	recordSandboxOwner(out, cl, info)
	writeSandboxEnvDoc(out, info, "mgit work")
	_, _ = fmt.Fprint(out, launchMessage(info))
	warnStaleBase(deps.warnings(), imageRefDigest(image)) // stderr, as every verb's is. Refs: MGIT-224
}

// upsertWorktreeEnvDoc writes the worktree's CLAUDE.md sandbox-env block for the
// given containment posture at creation time (no live sandbox yet). For an Open
// posture it states honestly that commands run on the host and containment is
// unavailable; for Pending it states the sandbox was requested and routed
// commands fail closed until it starts. A successful `--sandbox` launch later
// regenerates the block to the live (Active) posture via writeSandboxEnvDoc.
// Refs: MGIT-34, MGIT-11.11.2, MGIT-47
func upsertWorktreeEnvDoc(worktreePath string, c agentadapter.Containment) error {
	return agentadapter.UpsertClaudeMd(worktreePath, agentadapter.SandboxEnv{
		WorktreePath: worktreePath,
		NetworkMode:  model.NetworkModeNone,
		Containment:  c,
	})
}
