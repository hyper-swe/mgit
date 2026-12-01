// Command mgit-sandboxd is the per-platform sandbox helper daemon
// (FR-17.16): it owns VMM control (and any CGO) so core mgit stays
// pure-Go, serves an authenticated local unix socket, and exits when
// no sandboxes remain. Backends are wired in per platform
// (MGIT-11.5.x); a build without one refuses launches with
// ErrSandboxBackendUnavailable. Every manager is wrapped in the
// FR-17.26 global ceiling — there is no un-ceilinged launch path.
// Refs: FR-17.16, FR-17.26, NFR-17.6, MGIT-11.4.1
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/hyper-swe/mgit/internal/buildinfo"
	"github.com/hyper-swe/mgit/internal/reviewbind"
	"github.com/hyper-swe/mgit/internal/sandboxd"
	"github.com/hyper-swe/mgit/internal/sandboxd/backend/libkrun"
	"github.com/hyper-swe/mgit/internal/sandboxd/hostmem"
	"github.com/hyper-swe/mgit/internal/sandboxd/reviewsvc"
	"github.com/hyper-swe/mgit/internal/service"
)

// slogBackendAuditor records backend selections in the daemon's
// structured log; the durable sandbox_events record rides the service
// wiring (MGIT-11.9.x), which also audits each launch.
type slogBackendAuditor struct {
	logger *slog.Logger
}

// RecordBackendSelection logs one selection event.
func (a slogBackendAuditor) RecordBackendSelection(_ context.Context, detail string) error {
	a.logger.Warn("sandbox backend selected with reduced isolation",
		"event", "backend_selected", "detail", detail)
	return nil
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// daemonOpts is the parsed command-line configuration.
type daemonOpts struct {
	socket       string
	hostRoot     string
	repoRoot     string
	workDir      string
	backend      string
	idleGrace    time.Duration
	maxSandboxes int
	maxMemoryMB  int
	maxConns     int
	maxConcLands int
	maxLandBytes int64
	ackReduced   bool
	// reviewCredFD is an inherited descriptor holding the one review credential
	// (-1: none); reviewCredRef names it in the operator's maps.
	reviewCredFD  int
	reviewCredRef string
	// version prints the build and exits WITHOUT starting a daemon.
	version bool
	// vmm prints the linked VMM report (model.VMMReport) as JSON and exits
	// WITHOUT starting a daemon. Refs: MGIT-229
	vmm bool
}

// parseFlags parses argv. It returns nil opts with an exit code when the
// caller should stop (help → 0, parse error → 2).
func parseFlags(args []string, logSink io.Writer) (*daemonOpts, int) {
	flags := flag.NewFlagSet("mgit-sandboxd", flag.ContinueOnError)
	flags.SetOutput(logSink)
	o := &daemonOpts{}
	flags.StringVar(&o.socket, "socket", "", "unix socket path to serve (required)")
	flags.StringVar(&o.hostRoot, "host-root", "", "host config root holding images.lock + trust root (FR-17.13)")
	flags.StringVar(&o.repoRoot, "repo-root", "", "mgit repository root the land path imports into (defaults to the host-root's repo)")
	flags.StringVar(&o.workDir, "work-dir", "", "sandbox-local state root (overlays, sockets); never a worktree")
	flags.DurationVar(&o.idleGrace, "idle-grace", 30*time.Second, "zero-sandbox linger before exit")
	flags.IntVar(&o.maxSandboxes, "max-sandboxes", 0,
		"explicit override of the FR-17.26 concurrent-sandbox cap (0 = resolve from host policy's max_concurrent_sandboxes, default 8)")
	flags.IntVar(&o.maxMemoryMB, "max-memory-mb", 0,
		"explicit override of the FR-17.26 aggregate sandbox memory ceiling in MB "+
			"(0 = resolve host policy max_total_memory_percent against host physical memory)")
	flags.IntVar(&o.maxConns, "max-conns", 0, "max concurrent control connections (0 = daemon default)")
	flags.IntVar(&o.maxConcLands, "max-concurrent-lands", 0,
		"max concurrent in-flight lands; bounds buffered host RAM = cap x per-pool ceiling (0 = safe default)")
	flags.Int64Var(&o.maxLandBytes, "max-land-pool-bytes", 0,
		"per-pool host buffer ceiling in bytes (0 = land.DefaultLimits default, 4 GiB)")
	flags.StringVar(&o.backend, "backend", sandboxd.BackendRequestAuto,
		"sandbox backend: auto (platform hypervisor) or container (REDUCED isolation; requires --acknowledge-reduced-isolation)")
	flags.IntVar(&o.reviewCredFD, "review-credential-fd", -1, "inherited descriptor holding the review credential, read once (never an argument)")
	flags.StringVar(&o.reviewCredRef, "review-credential-ref", "", "the credential_ref the operator maps name for it")
	flags.BoolVar(&o.ackReduced, "acknowledge-reduced-isolation", false,
		"accept the container fallback's shared-kernel risk (recorded in the audit trail)")
	flags.BoolVar(&o.version, "version", false,
		"print the build (version, commit, date) and exit without starting the daemon")
	flags.BoolVar(&o.vmm, "vmm", false,
		"print, as JSON, the VMM this build links, where its libraries resolved and what stops it "+
			"booting a guest, and exit without starting the daemon")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil, 0
		}
		return nil, 2
	}
	return o, 0
}

// run wires flags into the daemon and blocks until exit. Split from
// main for testability (DI; no globals).
func run(args []string, out, logSink io.Writer) int {
	// The hidden re-exec subcommand: run ONE libkrun microVM and nothing
	// else. Dispatched before flag parsing — it is not a flag-shaped verb,
	// and the child must never wander into daemon startup. On success the
	// call never returns (libkrun exit()s with the guest's exit code).
	// Refs: ADR-010, MGIT-61.8
	if len(args) > 0 && args[0] == libkrun.ChildCommand {
		return libkrun.ChildMain(os.Stdin, logSink)
	}
	// The hidden probe subcommand behind --vmm on a libkrun build: make one
	// context (never started), report what the loader mapped. Refs: MGIT-229
	if len(args) > 0 && args[0] == libkrun.ProbeCommand {
		return libkrun.ProbeMain(out)
	}
	opts, code := parseFlags(args, logSink)
	if opts == nil {
		return code
	}
	// Answer --version before anything else touches the host: no socket is
	// bound, no host root is read, no backend is probed. It is the one flag
	// that must work on a machine where the daemon itself cannot run, because
	// "which build is this?" is the first question asked when it cannot.
	// It prints to STDOUT — the version is data a caller may capture, unlike
	// the daemon's structured log, which goes to stderr. Refs: MGIT-83
	if opts.version {
		// Self-identifying, like `mgit --version` — this string gets pasted
		// into bug reports next to mgit's, and "which binary is this?" should
		// not depend on the reader remembering the order.
		if _, err := fmt.Fprintln(out, "mgit-sandboxd version "+buildinfo.String()); err != nil {
			return 1
		}
		return 0
	}
	// --vmm, like --version, answers before anything touches the host: it is
	// asked precisely when a sandbox will not start. Refs: MGIT-229
	if opts.vmm {
		return writeVMMReport(out, describeHypervisor(context.Background()))
	}
	logger := slog.New(slog.NewJSONHandler(logSink, nil))
	if opts.socket == "" {
		logger.Error("missing required flag", "flag", "socket")
		return 2
	}
	clock := func() time.Time { return time.Now().UTC() }

	// Resolve the FR-17.26 FLEET ceiling from host policy BEFORE anything
	// expensive is wired: it depends on nothing but the policy file and the
	// host's own memory, and an operator reading the log needs to see what is
	// actually in force even on a boot that later fails at backend selection.
	// The policy store opened here is the one the service is wired with below,
	// so the ceiling and the launch path read the same policy. Refs: MGIT-98
	// Claim the host root BEFORE anything reads its index: a daemon that
	// rehydrated first and claimed second discarded a live sandbox another
	// daemon was serving, with a `killed` event that never happened (MGIT-197).
	claim, err := sandboxd.ClaimHostRoot(opts.hostRoot, opts.socket)
	if err != nil {
		// The error says which: another daemon holds it, or the claim itself
		// could not be taken (the text differs; the log line must not presume).
		logger.Error("sandbox host root could not be claimed", "event", "host_root_unclaimed", "error", err.Error())
		return 2
	}
	defer claim.Release()
	policyStore := newPolicyStore(opts.hostRoot, clock, logger)
	ceiling := resolveFleetCeiling(loadDaemonPolicy(policyStore, logger),
		ceilingOverrides{memoryMB: opts.maxMemoryMB, count: opts.maxSandboxes}, hostmem.TotalBytes, logger)

	// One PeerBinder is shared: the backend Binds each launch / Invalidates
	// each teardown to its host-observed peer identity, and the daemon owns
	// it to authorize incoming guest->host channels against those bindings
	// (SEC-10, the land/attestation accept path). Refs: FR-17.27
	peerBinder := sandboxd.NewPeerBinder(logger)

	// The notify controller owns each VM's per-VM guest->host land-ready
	// listener (the auto-land trigger, MGIT-11.10.11). It authorizes the inbound
	// peer against peerBinder before acting (SEC-10) and forwards to the verified
	// land path set after land wiring (SetLander below). The backend Registers a
	// listener per launch / Deregisters per teardown. A construction failure
	// leaves auto-land disabled but never blocks the host-initiated land path.
	notifyCtrl, err := sandboxd.NewNotifyController(peerBinder, sandboxd.UnixListen, logger)
	if err != nil {
		logger.Error("sandbox notify controller wiring failed", "error", err.Error())
		return 2
	}

	selected, landDialer, err := selectManager(backendSelection{
		backend: opts.backend, ackReduced: opts.ackReduced,
		hostRoot: opts.hostRoot, repoRoot: opts.repoRoot, workDir: opts.workDir,
		logger: logger, clock: clock,
		peerBinder: peerBinder,
		notifyReg:  notifyCtrl,
	})
	if err != nil {
		logger.Error("sandbox backend selection failed", "error", err.Error())
		return 2
	}

	// The ceiling wraps whichever backend was selected: launches never
	// reach a backend unadmitted (SEC-09). Both dimensions are live in a
	// default install and both come from host policy unless a flag overrides
	// them — memory since MGIT-98, count since MGIT-119 (before which the
	// policy's max_concurrent_sandboxes drove nothing and every daemon ran at
	// the flag's hard-coded 8) — and an undeclared launch is accounted at the
	// policy default it will actually receive.
	manager := sandboxd.NewCeilingManager(selected, ceiling.maxConcurrent,
		ceiling.maxTotalMemoryMB, ceiling.defaultMemoryMB)

	dcfg := sandboxd.Config{
		SocketPath: opts.socket, Manager: manager, RepoRoot: servedRepoRoot(opts),
		HostRoot: opts.hostRoot, HostRootClaim: claim,
		Logger: logger, Clock: clock, IdleGrace: opts.idleGrace, MaxConns: opts.maxConns,
		PeerBinder: peerBinder,
	}
	// Wire the dispatch service when a host root is configured: the daemon
	// then serves launch/exec/list/remove/status (going through the
	// service, never the manager). Without it the daemon greets only — a
	// loud warning, never a silent half-serving daemon.
	if opts.hostRoot != "" {
		svc, events, closeAudit, svcErr := buildSandboxService(manager, opts.hostRoot, policyStore, clock)
		if svcErr != nil {
			logger.Error("sandbox service wiring failed", "error", svcErr.Error())
			return 2
		}
		defer func() { _ = closeAudit() }()
		// Bring back what the PREVIOUS daemon registered, before serving a
		// single request. Registration is durable but supervision is not: this
		// process must reconcile the roster against reality (a never-booted
		// sandbox returns as `created`; one claiming a VM it cannot verify is
		// discarded with a terminal audit event) rather than start empty and
		// report a user's containment as "not found". Refs: MGIT-102
		if rehErr := rehydrateRegistry(context.Background(), svc, logger); rehErr != nil {
			logger.Error("sandbox registry rehydration failed", "error", rehErr.Error())
			return 2
		}
		dcfg.Service = svc
		// Passive worktree snapshots (MGIT-110, R-H234). The daemon observes
		// each supervised task's worktree for quiescence and records the
		// settled state under its own ref namespace, so an interrupted agent is
		// recoverable whether or not it checkpointed. It asks nothing of the
		// agent and writes nothing into the authored trail.
		dcfg.Watcher = buildSnapshotWatcher(svc, opts.repoRoot, opts.hostRoot, clock, logger)
		// The same service serves the guest->host artifact export verb: it
		// resolves task->sandbox, delegates the host-side copy to the backend's
		// export engine, and records the crossing in the append-only trail. A
		// backend that cannot export reports that per call (MGIT-73).
		dcfg.Exporter = svc
		// Review prepare (MGIT-333): checks a review request and signs what
		// would run. It needs the host signing key; without one the verb stays
		// unserved rather than issuing anything unkeyed.
		var reviewSvc *reviewsvc.Service
		var reviewCfg reviewsvc.RunnerConfig
		// The land path creates that key on first use, but it is wired later
		// in this start. Without this the first daemon on a new host root
		// served no review until it was restarted. Refs: FEAT-3.347.1.8
		if _, kerr := loadOrGenerateAttestor(opts.hostRoot, clock, logger); kerr != nil {
			logger.Warn("the host attestation key is not available", "reason", kerr.Error())
		}
		if rs, rerr := reviewsvc.New(opts.hostRoot, clock); rerr != nil {
			logger.Warn("review prepare is not served", "reason", rerr.Error())
		} else {
			dcfg.ReviewPreparer = rs
			// Review run (MGIT-333): the same service runs a prepared review on
			// the selected backend, which must deliver the bundle as a
			// launch-time image or the run refuses. The operator's binding
			// maps are read from the host root; the credential source is
			// optional (--review-credential-fd). A mapping that names an
			// egress policy goes behind the host egress stack wired below;
			// where this daemon has none, such a review is refused rather
			// than run without it.
			bindings, berr := reviewBindings(opts.reviewCredFD, opts.reviewCredRef, logger)
			if berr != nil {
				logger.Error("review run is not served", "reason", berr.Error())
			} else {
				reviewCfg = reviewsvc.RunnerConfig{Manager: manager, Backend: reviewBackendName(context.Background(), opts.backend), Bindings: bindings}
				rs.WithMapLoader(reviewbind.LoadMap).WithRunner(reviewCfg)
				dcfg.ReviewRunner = rs
				reviewSvc = rs
			}
		}

		// Wire host egress enforcement (allowlist proxy + restricted DNS) so
		// the service starts/stops it across each allowlist sandbox's
		// lifecycle, and capability escalation (deny->prompt->grant). No-op off
		// Linux and for none/open sandboxes. Refs: FR-17.8, FR-17.12
		egressWired := wireEgress(svc, events, clock, logger)
		if egressWired.Grants != nil {
			dcfg.Grants = egressWired.Grants
		}
		// A review guest whose mapping names an egress policy goes behind the
		// same host stack; without one, such a review refuses. Refs: MGIT-344
		if reviewSvc != nil && egressWired.Review != nil {
			reviewCfg.Egress = egressWired.Review
			reviewSvc.WithRunner(reviewCfg)
		}

		// Wire the egress-policy verbs (MGIT-72): change a sandbox's allowlist
		// without relaunching it. The enforcer differs by backend — the
		// daemon's own runner on firecracker, a re-exec'd VM child over the
		// control channel on libkrun — so the controller is selected per
		// platform and the service depends on neither. With no controller the
		// verbs report UNSERVED, never a silent success.
		//
		// The sandbox service is passed as the PENDING stager: it holds the
		// registrations and their launch options, so a sandbox whose VM lazy
		// provisioning has not booted yet gets the policy staged onto its
		// pending launch instead of a dial to a control socket that does not
		// exist — the MGIT-109 defect, which hit the documented setup path.
		// Refs: MGIT-72, MGIT-109, FR-17.10, FR-17.18, SEC-04
		if ctrl := selectPolicyController(
			platformPolicyController(opts.workDir, logger), egressWired); ctrl != nil {
			policySvc, policyErr := service.NewEgressPolicyService(ctrl, svc, events, clock)
			if policyErr != nil {
				logger.Error("live egress policy wiring failed; policy verbs will not be served",
					"error", policyErr.Error())
			} else {
				dcfg.Policy = policySvc
			}
		}

		// Wire one-way guest->host port publishing (SEC-09): the service then
		// binds 127.0.0.1 host listeners per published port at boot and tears
		// them down at teardown. No-op off Linux. Refs: SEC-09, FR-17.8
		wirePortPublish(svc, opts.workDir, logger)

		// Wire the land path when the host repo is reachable. A failure here is
		// non-fatal: the daemon still serves launch/exec/list/remove/status,
		// but `mgit sandbox land` reports "not served" until land is wired.
		lander, closeLand, landErr := buildLandService(landWiring{
			hostRoot: opts.hostRoot, repoRoot: opts.repoRoot, landDialer: landDialer,
			resolver: svc, events: events, policy: policyStore, peerBinder: peerBinder,
			maxConcurrentLands: opts.maxConcLands, maxPoolBytes: opts.maxLandBytes,
			clock: clock, logger: logger,
		})
		if landErr != nil {
			logger.Warn("sandbox land path not wired; land will not be served",
				"event", "land_unwired", "error", landErr.Error())
		} else {
			defer func() { _ = closeLand() }()
			dcfg.Lander = lander
			// Wire the SAME verified land path behind the auto-land trigger: a
			// guest->host notification runs exactly the host-initiated land
			// (LandService.Land) the `mgit sandbox land` verb routes through, so
			// all verification stays host-side (SEC-01). Refs: MGIT-11.10.11
			notifyCtrl.SetLander(lander)
		}
	} else {
		logger.Warn("sandboxd serving greet-only: --host-root not set; no sandbox operations will be served",
			"event", "greet_only")
	}

	daemon, err := sandboxd.New(dcfg)
	if err != nil {
		logger.Error("sandboxd configuration invalid", "error", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := daemon.Run(ctx); err != nil {
		logger.Error("sandboxd exited with error", "error", fmt.Sprintf("%v", err))
		return 1
	}
	return 0
}

// servedRepoRoot names the repository this daemon serves, for its host-wide
// record and its self-drain when the root vanishes: --repo-root when given,
// else the repository the host root sits in (<repo>/.mgit/sandbox).
// Refs: MGIT-191
func servedRepoRoot(o *daemonOpts) string {
	if o.repoRoot != "" {
		return o.repoRoot
	}
	if o.hostRoot != "" && filepath.Base(o.hostRoot) == "sandbox" && filepath.Base(filepath.Dir(o.hostRoot)) == ".mgit" {
		return filepath.Dir(filepath.Dir(o.hostRoot))
	}
	return ""
}
