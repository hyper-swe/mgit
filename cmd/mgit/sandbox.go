package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/hyper-swe/mgit/internal/controlproto"
	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/sandboxd"
	"github.com/hyper-swe/mgit/internal/sandboxd/staging"
)

// sandboxClient is the control-plane client surface the sandbox commands
// drive. *sandboxd.Client satisfies it; tests inject a fake. The CLI talks
// to the daemon ONLY through this — never the Store or Manager.
// Refs: FR-17.34, MGIT-11.10.9
type sandboxClient interface {
	Launch(ctx context.Context, opts model.SandboxLaunchOptions) (*model.SandboxInfo, error)
	Exec(ctx context.Context, taskID string, req model.ExecRequest, stdout, stderr io.Writer) (sandboxd.ExecOutcome, error)
	List(ctx context.Context) ([]model.SandboxInfo, error)
	Status(ctx context.Context, taskID string) (*model.SandboxInfo, error)
	Remove(ctx context.Context, taskID string, force bool) error
	Land(ctx context.Context, taskID string) (*controlproto.LandResult, error)
	// ExportArtifact brings a guest-built artifact out of a task's sandbox to
	// a HOST-NAMED destination (MGIT-73). Both paths are host-supplied.
	ExportArtifact(ctx context.Context, taskID string,
		req model.ArtifactExportRequest) (*model.ArtifactExportResult, error)
	// Grants lists a task's pending capability requests; Grant approves one by
	// its host-observed key (the deny->prompt->grant flow, FR-17.12).
	Grants(ctx context.Context, taskID string) ([]controlproto.PendingGrant, error)
	Grant(ctx context.Context, taskID, key string) (*controlproto.GrantResult, error)
	// SetEgressPolicy replaces a RUNNING sandbox's egress allowlist without
	// relaunching it (empty entries = full revoke); EgressPolicy reports the
	// one in force. Refs: MGIT-72
	SetEgressPolicy(ctx context.Context, taskID string, entries []string, drain bool) (*controlproto.PolicyResult, error)
	EgressPolicy(ctx context.Context, taskID string) (*controlproto.PolicyResult, error)
	// Shell attaches an interactive session to a task's sandbox (T2
	// confined-agent, MGIT-11.11.4), proxying the supplied stdin/stdout/
	// stderr and returning the session exit code.
	Shell(ctx context.Context, taskID string, stdin io.Reader, stdout, stderr io.Writer) (int, error)
	// SyncWorktree re-stages the task's host worktree into its running guest,
	// or (DryRun) reports the classification without touching it. A conflict
	// returns BOTH the error and the report naming what it refused.
	// Refs: MGIT-76
	SyncWorktree(ctx context.Context, taskID string, opts model.WorktreeSyncOptions) (*model.WorktreeSyncReport, error)
	VerifyGuestView(ctx context.Context, taskID string) (*model.GuestViewReport, error)
	// DaemonIdentity names the daemon this client talks to — the repository
	// root it is keyed on and its socket — so a refusal can say which registry
	// it consulted (MGIT-196). Empty strings mean the client cannot say.
	DaemonIdentity() (repoRoot, socket string)
}

// connectFunc resolves a live daemon (activation + greeting-verified) and
// returns a client for it, or a clear error when the backend is
// unavailable — never a silent local fallback (running untrusted task work
// outside the sandbox would defeat FR-17 containment). Injected so the
// commands are testable without spawning a real daemon.
type connectFunc func(ctx context.Context) (sandboxClient, error)

// exitError carries a child exit status out of a command so main can
// propagate it as the process exit code. It is silenced (SilenceErrors) so
// the bare status never prints as an "Error:" line.
type exitError struct{ code int }

// launchMessage reports what actually happened, which under LAZY provisioning
// is usually registration rather than a boot: `sandbox launch` and
// `work --sandbox` record the sandbox and the microVM starts on first use
// (FR-17.9, FR-17.10). Printing "Launched" over a sandbox in state `created`
// invited precisely the reading MGIT-92 exists to kill — that containment was
// already established — and it did so in the one line the operator reads.
// A sandbox that really is running still says so. Refs: MGIT-92, FR-17.9
func launchMessage(info *model.SandboxInfo) string {
	if info.State == model.StateCreated {
		return fmt.Sprintf("Registered sandbox %s for task %s (%s; the microVM boots on first use, "+
			"and that boot fails closed if its guest does not come up)\n", info.ID, info.TaskID, info.State)
	}
	return fmt.Sprintf("Launched sandbox %s for task %s (%s)\n", info.ID, info.TaskID, info.State)
}

func (e *exitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

// sandboxCmd is the production `mgit sandbox` command group.
// Refs: FR-17, MGIT-11.10.9
func sandboxCmd() *cobra.Command {
	return newSandboxCmd(productionSandboxConnect)
}

// newSandboxCmd builds the command group around an injected connector.
func newSandboxCmd(connect connectFunc) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sandbox",
		Short: "Run task work in a hardware-isolated microVM sandbox (FR-17)",
	}
	cmd.AddCommand(
		sandboxLaunchCmd(connect),
		sandboxExecCmd(connect),
		sandboxLandCmd(connect),
		sandboxExportCmd(connect), // guest->host artifact export (MGIT-73)
		sandboxReviewCmd(connect), // isolated read-only review: prepare (MGIT-333)
		sandboxListCmd(connect),
		sandboxStatusCmd(connect),
		sandboxPublishedCmd(connect), // list a task's one-way published ports (SEC-09)
		sandboxRemoveCmd(connect),
		sandboxGrantsCmd(connect),            // list pending capability requests (deny->prompt, MGIT-11.9.4)
		sandboxGrantCmd(connect),             // approve one pending capability request
		sandboxPolicyCmd(connect),            // live egress policy: set/revoke/show (MGIT-72)
		sandboxShellCmd(connect),             // T2 confined-agent interactive attach (MGIT-11.11.4)
		sandboxSyncCmd(connect),              // re-stage the host worktree into a running guest (MGIT-76)
		sandboxDaemonsCmd(hostDaemonsDeps()), // host-wide daemon view + scoped stop (MGIT-191)
		sandboxImageCmd(),
		sandboxBaseCmd(),              // host-local image registry (no daemon)
		sandboxClaudeHookCmd(connect), // hidden: Claude Code PreToolUse hook (MGIT-11.11.1)
		sandboxCodexHookCmd(connect),  // hidden: Codex PreToolUse hook (MGIT-149)
		sandboxCursorHookCmd(connect), // hidden: Cursor beforeShellExecution hook (MGIT-149)
	)
	addTaskIDHelp(cmd)
	return cmd
}

// sandboxLandCmd pulls a task's guest commits over the land channel and
// imports them host-side through the verified land path. Refs: FR-17.5, MGIT-11.10.10
func sandboxLandCmd(connect connectFunc) *cobra.Command {
	var task string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "land --" + canonicalTaskFlag + " <id>",
		Short: "Land a task's sandbox commits onto the host branch (verified host-side)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if task == "" {
				return fmt.Errorf("--task-id is required")
			}
			cl, err := connect(cmd.Context())
			if err != nil {
				return err
			}
			res, err := cl.Land(cmd.Context(), task)
			if err != nil {
				return err
			}
			return writeLandResult(cmd.OutOrStdout(), res, asJSON, task)
		},
	}
	bindTaskIDFlag(cmd, &task, "task ID whose sandbox commits to land (required)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output as JSON")
	return cmd
}

// writeLandResult renders a land outcome as JSON or a human summary.
func writeLandResult(w io.Writer, res *controlproto.LandResult, asJSON bool, task string) error {
	if res == nil {
		res = &controlproto.LandResult{}
	}
	if asJSON {
		return json.NewEncoder(w).Encode(res)
	}
	if res.Commits == 0 {
		_, _ = fmt.Fprintf(w, "Nothing to land for task %s (no new commits)\n", task)
		return nil
	}
	_, _ = fmt.Fprintf(w, "Landed %d commit(s) for task %s onto %s\n", res.Commits, task, res.Branch)
	return nil
}

// sandboxLaunchCmd registers (lazily provisions) a sandbox for a task.
func sandboxLaunchCmd(connect connectFunc) *cobra.Command {
	var task, worktree, image, network string
	var allow, publish []string
	var asJSON, noGuestRepo bool
	var res resourceFlags
	cmd := &cobra.Command{
		Use:   "launch --" + canonicalTaskFlag + " <id> --worktree <path>",
		Short: "Register a sandbox for a task (the VM boots on first exec)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if task == "" || worktree == "" {
				return fmt.Errorf("--task-id and --worktree are required")
			}
			// The CLI knows the grammar; refuse a malformed id with the rule
			// before any base is resolved or any daemon dialed. Refs: MGIT-207
			if _, err := model.ParseTaskID(task); err != nil {
				return err
			}
			if err := sandboxPlatformRefusal(sandboxHostOS); err != nil {
				return err
			}
			if image == "" {
				var err error
				if image, err = repoGuestBaseRef(cmd.OutOrStdout()); err != nil {
					return err
				}
			}
			// One-way published ports (SEC-09): host 127.0.0.1:<host> reaches the
			// guest's <guest>. Parsed and validated host-side before the RPC.
			ports, err := parsePublishPorts(publish)
			if err != nil {
				return err
			}
			cl, err := connect(cmd.Context())
			if err != nil {
				return err
			}
			opts := model.SandboxLaunchOptions{
				TaskID: task, WorktreePath: canonicalPath(worktree), ImageRef: image,
				Network:      model.NetworkPolicy{Mode: network, Allowlist: allow},
				PublishPorts: ports,
				NoGuestRepo:  noGuestRepo,
			}
			// Declared caps travel with the launch; the daemon bounds them
			// against host policy and refuses (never clamps) an over-large
			// request. Refs: R-H212
			res.apply(&opts)
			info, err := cl.Launch(cmd.Context(), opts)
			if err != nil {
				return err
			}
			// Name the owning repository inside the worktree, so verbs run from
			// there reach this daemon and not a phantom of their own (MGIT-196).
			recordSandboxOwner(cmd.ErrOrStderr(), cl, info)
			// Regenerate the worktree's CLAUDE.md env section to match this
			// sandbox's network posture (MGIT-11.11.2).
			writeSandboxEnvDoc(cmd.ErrOrStderr(), info, "mgit sandbox launch")
			if err := writeSandbox(cmd.OutOrStdout(), info, asJSON, launchMessage(info)); err != nil {
				return err
			}
			// A base composed by another mgit is said here, where the sandbox
			// is created, not only in doctor. Refs: MGIT-224
			warnStaleBase(cmd.ErrOrStderr(), imageRefDigest(image))
			writeGitViewNote(cmd.ErrOrStderr(), worktree, task, noGuestRepo)
			return nil
		},
	}
	bindTaskIDFlag(cmd, &task, "task ID to bind (required)")
	cmd.Flags().StringVar(&worktree, "worktree", "", "worktree path the sandbox mounts (required)")
	cmd.Flags().StringVar(&image, "image", "",
		"digest-pinned image reference <name>@sha256:<hex>; defaults to this repo's registered guest base")
	cmd.Flags().StringVar(&network, "network", model.NetworkModeNone, "network mode: none | allowlist | open")
	cmd.Flags().StringArrayVar(&allow, "allow", nil, "allowlist entry (repeatable; allowlist mode only)")
	cmd.Flags().StringArrayVar(&publish, "publish", nil,
		"one-way published port HOST:GUEST or PORT (repeatable; host binds 127.0.0.1 only, SEC-09)")
	cmd.Flags().BoolVar(&noGuestRepo, "no-guest-repo", false,
		"do not give the guest a repository (by default it gets the delivered files as one base commit, with no host history)")
	bindResourceFlags(cmd, &res)
	cmd.Flags().BoolVar(&asJSON, "json", false, "output as JSON")
	return cmd
}

// parsePublishPorts parses repeatable --publish flags into validated one-way
// port mappings (SEC-09). Each spec is "HOST:GUEST" (distinct host/guest
// ports) or a bare "PORT" (host and guest the same). All input is hostile:
// each mapping is validated at the boundary (loopback-only host bind, no
// privileged or duplicate host ports) before it ever reaches the daemon.
// Refs: SEC-09, FR-17.8
func parsePublishPorts(specs []string) ([]model.PortPublish, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	ports := make([]model.PortPublish, 0, len(specs))
	for _, spec := range specs {
		host, guest, found := strings.Cut(spec, ":")
		if !found {
			guest = host // bare PORT: host and guest the same
		}
		hp, herr := strconv.Atoi(strings.TrimSpace(host))
		gp, gerr := strconv.Atoi(strings.TrimSpace(guest))
		if herr != nil || gerr != nil {
			return nil, fmt.Errorf("invalid --publish %q: want HOST:GUEST or PORT (integers)", spec)
		}
		ports = append(ports, model.PortPublish{HostPort: hp, GuestPort: gp})
	}
	// Validate the whole set at the boundary (privileged/duplicate/range)
	// before the RPC, so a bad mapping is rejected with a clear message.
	if err := (model.SandboxLaunchOptions{
		TaskID: "MGIT-0.0", WorktreePath: "x", ImageRef: validationStubImageRef,
		Network: model.NetworkPolicy{Mode: model.NetworkModeNone}, PublishPorts: ports,
	}).Validate(); err != nil {
		return nil, fmt.Errorf("invalid published ports: %w", err)
	}
	return ports, nil
}

// validationStubImageRef is a syntactically valid digest-pinned image
// reference used only to exercise SandboxLaunchOptions.Validate for the
// publish-port subset in parsePublishPorts (the real image is validated by
// the daemon on launch).
const validationStubImageRef = "x@sha256:0000000000000000000000000000000000000000000000000000000000000000"

// sandboxShellCmd attaches an interactive session to a task's sandbox, the
// T2 fully-confined-agent attach surface (ADR-005, MGIT-11.11.4). It
// proxies stdin/stdout/stderr to the guest session and propagates the exit
// code. Fail-closed: an unavailable daemon is a clear error, never a local
// shell. Refs: MGIT-11.11.4
func sandboxShellCmd(connect connectFunc) *cobra.Command {
	var task string
	cmd := &cobra.Command{
		Use:           "shell --" + canonicalTaskFlag + " <id>",
		Short:         "Attach an interactive session to a task's sandbox (T2 confined agent)",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if task == "" {
				return printErr(cmd.ErrOrStderr(), fmt.Errorf("--task-id is required"))
			}
			cl, err := connect(cmd.Context())
			if err != nil {
				return printErr(cmd.ErrOrStderr(), err)
			}
			code, err := cl.Shell(cmd.Context(), task, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
			if err != nil {
				return printErr(cmd.ErrOrStderr(), err)
			}
			if code != 0 {
				return &exitError{code: code}
			}
			return nil
		},
	}
	bindTaskIDFlag(cmd, &task, "task ID whose sandbox to attach (required)")
	return cmd
}

// sandboxListCmd lists registered sandboxes.
func sandboxListCmd(connect connectFunc) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List registered sandboxes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, err := connect(cmd.Context())
			if err != nil {
				return err
			}
			list, err := cl.List(cmd.Context())
			if err != nil {
				return err
			}
			if asJSON {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(list)
			}
			if len(list) == 0 {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "no sandboxes")
				return nil
			}
			for _, sb := range list {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", sb.TaskID, sb.State, sb.ID)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output as JSON")
	return cmd
}

// sandboxStatusCmd shows the sandbox bound to a task.
func sandboxStatusCmd(connect connectFunc) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status <task-id>",
		Short: "Show the sandbox bound to a task",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := connect(cmd.Context())
			if err != nil {
				return err
			}
			info, err := cl.Status(cmd.Context(), args[0])
			if err != nil {
				return explainNotFound(cmd.Context(), cl, err)
			}
			// The effective resource caps are part of status on purpose: an
			// agent must be able to READ its ceiling rather than infer it
			// from a build that died against it (R-H212).
			if err := writeSandbox(cmd.OutOrStdout(), info, asJSON,
				fmt.Sprintf("%s\t%s\t%s\n%s%s%s", info.TaskID, info.State, info.ID, capsLine(info), deadLine(info),
					bootFailureLine(info))); err != nil {
				return err
			}
			warnStaleBase(cmd.ErrOrStderr(), info.ImageDigest) // Refs: MGIT-224
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output as JSON")
	return cmd
}

// sandboxPublishedCmd lists the one-way published ports of a task's sandbox
// (SEC-09): each host 127.0.0.1:<host> reaches the guest's <guest>. It is the
// read side of the publish escape hatch — ports are declared at launch
// (--publish) and surface here. Refs: SEC-09, FR-17.8
func sandboxPublishedCmd(connect connectFunc) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "published <task-id>",
		Short: "List a task sandbox's one-way published ports (host 127.0.0.1 -> guest)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := connect(cmd.Context())
			if err != nil {
				return err
			}
			info, err := cl.Status(cmd.Context(), args[0])
			if err != nil {
				return explainNotFound(cmd.Context(), cl, err)
			}
			return writePublishedPorts(cmd.OutOrStdout(), info, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output as JSON")
	return cmd
}

// writePublishedPorts renders a sandbox's published ports as JSON or human
// lines (host 127.0.0.1:<host> -> guest:<guest>). Refs: SEC-09
func writePublishedPorts(w io.Writer, info *model.SandboxInfo, asJSON bool) error {
	ports := []model.PortPublish{}
	if info != nil {
		ports = info.PublishPorts
	}
	if asJSON {
		return json.NewEncoder(w).Encode(ports)
	}
	if len(ports) == 0 {
		_, _ = fmt.Fprintln(w, "no published ports")
		return nil
	}
	for _, p := range ports {
		_, _ = fmt.Fprintf(w, "127.0.0.1:%d -> guest:%d\n", p.HostPort, p.GuestPort)
	}
	return nil
}

// sandboxRemoveCmd tears down a task's sandbox.
func sandboxRemoveCmd(connect connectFunc) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "remove <task-id>",
		Short: "Tear down a task's sandbox",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := connect(cmd.Context())
			if err != nil {
				return err
			}
			// The owner record launch wrote into the worktree retires with the
			// binding (MGIT-196). Status is best-effort here: a daemon that cannot
			// say where the worktree is leaves the record for the next launch to
			// rewrite, and Remove below still speaks for the binding itself.
			info, _ := cl.Status(cmd.Context(), args[0])
			if err := cl.Remove(cmd.Context(), args[0], force); err != nil {
				return explainNotFound(cmd.Context(), cl, err)
			}
			clearSandboxOwner(cmd.ErrOrStderr(), info, args[0])
			removeSandboxBlocks(cmd.ErrOrStderr(), info)
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Removed sandbox for task %s\n", args[0])
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "force teardown of a running VM")
	return cmd
}

// writeSandbox renders one sandbox as JSON or the supplied human line.
func writeSandbox(w io.Writer, info *model.SandboxInfo, asJSON bool, humanLine string) error {
	if asJSON {
		return json.NewEncoder(w).Encode(info)
	}
	_, _ = io.WriteString(w, humanLine)
	return nil
}

// printErr writes a clear error line and returns the error unchanged, so
// exec can surface failures itself under SilenceErrors.
func printErr(w io.Writer, err error) error {
	_, _ = fmt.Fprintf(w, "mgit sandbox: %v\n", err)
	return err
}

// bootFailureLine names the last failed boot, so a sandbox whose first boot
// failed does not read "created" like one nobody has used. The cause is the
// boot's own error; the next exec retries the boot. Refs: MGIT-231
func bootFailureLine(info *model.SandboxInfo) string {
	f := info.LastBootFailure
	if f == nil {
		return ""
	}
	return fmt.Sprintf("last boot FAILED at %s: %s\nthe next command in this sandbox boots it again; "+
		"`mgit doctor` checks the daemon and its base\n", f.At.UTC().Format(time.RFC3339), f.Cause)
}

// deadLine explains a dead sandbox on the status line, so a reader who only
// asked for status is not left to discover the remedy from a refused exec.
// Refs: MGIT-99
func deadLine(info *model.SandboxInfo) string {
	if info.State != model.StateDead {
		return ""
	}
	return fmt.Sprintf("the guest stopped answering and nothing runs in it: `mgit sandbox remove %s --force`, "+
		"then relaunch (any `mgit run` prints the exact command, declared memory kept)\n", info.TaskID)
}

// writeGitViewNote tells a launch on a tree with git metadata that the guest
// gets the files, not the repository, and how to give it one (FEAT-6.114).
// It is printed only when the guest repository is off (--no-guest-repo):
// by default the guest has one and there is nothing to say (FEAT-6.114.1).
func writeGitViewNote(w io.Writer, worktree, task string, noGuestRepo bool) {
	if !noGuestRepo {
		return
	}
	if note := staging.GitMetadataNote(worktree, task); note != "" {
		_, _ = io.WriteString(w, note)
	}
}
