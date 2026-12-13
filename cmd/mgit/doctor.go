package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/hyper-swe/mgit/internal/controlproto"
	"github.com/hyper-swe/mgit/internal/doctor"
	"github.com/hyper-swe/mgit/internal/guestnet"
	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/sandboxd"
	"github.com/hyper-swe/mgit/internal/sandboxd/daemonrec"
	"github.com/hyper-swe/mgit/internal/sandboxd/guestbase"
	"github.com/hyper-swe/mgit/internal/sandboxd/images"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
)

// doctorCmd runs the standing checks for conditions that have already cost
// someone a diagnosis.
//
// Each check converts one closed incident, per R-H300 rule 5 — an incident is
// not finished until the thing that went wrong becomes a thing the tool asks
// itself. The output names the incident behind each check, so the reason it
// exists outlives the people who remember it. Refs: MGIT-162, R-H300
func doctorCmd(connect connectFunc) *cobra.Command {
	return doctorCmdWith(connect, listHostDaemons)
}

// hostDaemonLister lists and judges every sandbox daemon record on the host.
type hostDaemonLister func(context.Context) ([]daemonrec.Listed, error)

// doctorCmdWith builds doctor over an injected daemon lister: production
// reads the host's real records (doctorCmd), and the doctor wiring tests
// inject their own, so another session's daemon cannot decide their verdict.
// Refs: MGIT-262, MGIT-162
func doctorCmdWith(connect connectFunc, listDaemons hostDaemonLister) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check this repository and its sandbox for known-bad conditions",
		Long: "Runs cheap standing checks for conditions that have already broken something " +
			"for someone. A check reports ok, failed, or not-checked — and a not-checked " +
			"check is an absence of evidence, never a pass.",
		Args: cobra.NoArgs,
		// The non-zero exit is the verdict; the report above it is the
		// message. Letting cobra also print "Error: exit status 1" adds a
		// line that names nothing and reads like a malfunction of doctor
		// rather than a finding by it. Refs: MGIT-162
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			app, err := openDoctorApp()
			if err != nil {
				// SilenceErrors above plus main's bare exit made this an exit 1
				// with nothing on either stream (MGIT-196). Nothing is silent.
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "mgit doctor: %v\n", err)
				return err
			}
			defer app.Close()

			results := doctor.Run(cmd.Context(), doctorChecks(app, connect, listDaemons))
			if asJSON {
				if err := json.NewEncoder(cmd.OutOrStdout()).Encode(
					map[string]any{"checks": results}); err != nil {
					return fmt.Errorf("encode doctor report: %w", err)
				}
			} else {
				_, _ = fmt.Fprint(cmd.OutOrStdout(), doctor.Render(results))
			}
			if doctor.Failed(results) {
				// Exit non-zero on a FAILED check only. A check that could not
				// run must never fail the exit code, or readers learn to
				// ignore it — which is how a gate stops being consulted.
				return &exitError{code: 1}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit the report as JSON")
	return cmd
}

// openDoctorApp opens the repository doctor should examine for the cwd. A
// sandbox worktree that names its owner (a directory `mgit sandbox launch
// --worktree` decorated, MGIT-196) is examined AS the owning repository, bound
// to the recorded task — the repository `mgit run` from there is routed to. A
// .mgit that is neither a store, a linked worktree, nor an owned sandbox
// worktree is refused with the reason, never opened as an empty repository.
// Refs: MGIT-196
func openDoctorApp() (*App, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("get working directory: %w", err)
	}
	root, err := findRepoRoot(cwd)
	if err != nil {
		return nil, err
	}
	_, isWorktree, err := gitstore.ReadWorktreeMarker(root)
	if err != nil {
		return nil, fmt.Errorf("read worktree marker: %w", err)
	}
	if isWorktree {
		return openAppAt(cwd)
	}
	owner, hasOwner, err := gitstore.ReadSandboxOwner(root)
	if err != nil {
		return nil, err
	}
	if hasOwner {
		app, err := OpenApp(owner.RepoRoot)
		if err != nil {
			return nil, fmt.Errorf("open the owning repository %s named by %s/.mgit/sandbox-owner: %w",
				owner.RepoRoot, root, err)
		}
		app.BoundTask = owner.Task
		return app, nil
	}
	if !gitstore.StorePresent(root) && gitstore.LaunchDecorated(root) {
		return nil, storelessMgitError(root)
	}
	return openAppAt(cwd)
}

// doctorBinding resolves, once, the task doctor's guest rows ask about: the
// bound task of a linked worktree or an owned sandbox worktree, else — as
// `mgit run` resolves — the registered sandbox whose worktree covers the cwd.
// When none covers it, the reason is the one `mgit run` prints there, so the
// two views cannot disagree (MGIT-196). Refs: MGIT-196
type doctorBinding struct {
	app     *App
	connect connectFunc
	once    sync.Once
	task    string
	err     error
}

func (b *doctorBinding) resolve(ctx context.Context) (string, error) {
	b.once.Do(func() {
		if b.app.BoundTask != "" {
			b.task = b.app.BoundTask
			return
		}
		_, _, sb, err := resolveRun(ctx, b.connect, os.Getwd)
		if err != nil {
			b.err = err
			return
		}
		b.task = sb.TaskID
	})
	return b.task, b.err
}

// doctorChecks assembles the checks with their real probes.
func doctorChecks(app *App, connect connectFunc, listDaemons hostDaemonLister) []doctor.Check {
	binding := &doctorBinding{app: app, connect: connect}
	vmm := memoVMM(probeDaemonVMM)
	return onPlatform(sandboxHostOS, []doctor.Check{
		doctor.NestedGitCheck{Scan: func() ([]string, error) {
			return gitstore.NewWorktreeStore(app.Repo).RecordedNestedRepos(context.Background())
		}},
		doctor.SandboxBlockCheck{Stale: func(ctx context.Context) ([]string, error) {
			return staleSandboxBlocks(ctx, app, connect)
		}},
		doctor.GuestLocalhostCheck{Probe: func(ctx context.Context) (string, error) {
			task, err := binding.resolve(ctx)
			if err != nil {
				return "", err
			}
			return probeGuestLocalhost(ctx, connect, task)
		}},
		doctor.BaseCurrencyCheck{Inspect: inspectBaseCurrency},
		doctor.BaseReleaseCheck{Inspect: inspectBaseCurrency},
		doctor.ResponseCapCheck{Probe: func(ctx context.Context, bytes int) (doctor.EchoReply, error) {
			return probeResponseCap(ctx, connect, bytes)
		}},
		doctor.GuestSyncVerifyCheck{Probe: func(ctx context.Context) (string, error) {
			task, err := binding.resolve(ctx)
			if err != nil {
				return "", err
			}
			return probeGuestSyncVerify(ctx, connect, task)
		}},
		doctor.GuestDeliveryCheck{Probe: func(ctx context.Context) (*model.GuestViewReport, error) {
			task, err := binding.resolve(ctx)
			if err != nil {
				return nil, err
			}
			return probeGuestDelivery(ctx, connect, task)
		}},
		doctor.DaemonLoadsCheck{Probe: probeDaemonLoads},
		doctor.ServingDaemonVersionCheck{List: listDaemons, CLI: versionString(), RepoRoot: func() (string, error) {
			cwd, err := os.Getwd()
			if err != nil {
				return "", err
			}
			return sandboxRepoRoot(cwd)
		}},
		doctor.DaemonVMMCheck{Probe: vmm, GOOS: runtime.GOOS},
		doctor.BaseBootsCheck{VMM: vmm, Inspect: inspectBaseShape},
		doctor.HostDaemonsCheck{List: listDaemons},
		doctor.DuplicateDaemonsCheck{List: listDaemons},
		doctor.KVMDeviceCheck{GOOS: sandboxHostOS, VMM: vmm},
	})
}

// sandboxRows are the doctor rows that need a sandbox, each with its incident.
var sandboxRows = map[string]string{
	"guest/localhost":     "MGIT-159",
	"base/currency":       "MGIT-174",
	"base/release":        "MGIT-219",
	"daemon/response-cap": "MGIT-160",
	"guest/sync-verify":   "MGIT-192",
	"guest/delivery":      "MGIT-164",
	"daemon/loads":        "MGIT-206",
	"daemon/vmm":          "MGIT-229",
	"base/boots":          "MGIT-230.4",

	"daemon/serving-version": "MGIT-221",

	"worktree/sandbox-block": "HSWE-47.8",
}

// onPlatform replaces the sandbox rows on a platform the sandbox refuses, so
// doctor says what the sandbox commands say there. Refs: HSWE-17.58.2
func onPlatform(goos string, checks []doctor.Check) []doctor.Check {
	refusal := sandboxPlatformRefusal(goos)
	if refusal == nil {
		return checks
	}
	for i, c := range checks {
		if incident, ok := sandboxRows[c.Name()]; ok {
			checks[i] = doctor.PlatformUnavailableCheck{Row: c.Name(), Incident: incident, Refusal: refusal}
		}
	}
	return checks
}

// probeGuestDelivery asks the daemon what the bound task's guest reads for
// the paths last delivered to it. The daemon owns the delivered manifest and
// the exec channel; the CLI does not read the daemon's state directory
// itself. Refs: MGIT-164, MGIT-154
func probeGuestDelivery(ctx context.Context, connect connectFunc, taskID string) (*model.GuestViewReport, error) {
	if taskID == "" {
		return nil, errors.New("no sandbox: this directory is not bound to a task worktree")
	}
	cl, err := connect(ctx)
	if err != nil {
		return nil, fmt.Errorf("no sandbox daemon reachable: %w", err)
	}
	return cl.VerifyGuestView(ctx, taskID)
}

// probeGuestSyncVerify asks the task's guest which of the two tools a sync's
// guest-side confirmation relies on it has: sha256sum, to read a delivered
// digest with, and a writable /proc/sys/vm/drop_caches, to invalidate its
// cached view with. Each present tool is printed on its own line; the check
// reads the lines. Refs: MGIT-192
func probeGuestSyncVerify(ctx context.Context, connect connectFunc, taskID string) (string, error) {
	if taskID == "" {
		return "", errors.New("no sandbox: this directory is not bound to a task worktree")
	}
	cl, err := connect(ctx)
	if err != nil {
		return "", fmt.Errorf("no sandbox daemon reachable: %w", err)
	}
	const script = "command -v sha256sum >/dev/null 2>&1 && echo sha256sum; " +
		"[ -w /proc/sys/vm/drop_caches ] && echo drop_caches; exit 0"
	var out, errOut strings.Builder
	res, err := cl.Exec(ctx, taskID, model.ExecRequest{Command: []string{"sh", "-c", script}}, &out, &errOut)
	if err != nil {
		return "", err
	}
	if code := res.ExitCode; code != 0 {
		return "", fmt.Errorf("the guest's shell exited %d: %s", code, strings.TrimSpace(errOut.String()))
	}
	return out.String(), nil
}

// echoer is the one verb the response-cap probe needs. It is asserted on the
// connected client rather than added to sandboxClient, so a client without
// it reports that it cannot ask — a not-checked, never a pass. Refs: MGIT-175
type echoer interface {
	Echo(ctx context.Context, bytes int) (*sandboxd.EchoOutcome, error)
}

// probeResponseCap asks the daemon for a control response of exactly bytes
// and reports what came back: intact, refused (the daemon's words), or
// arrived-but-wrong (how). Anything that stops it asking at all is an error,
// so the check reports not-checked with the reason. Refs: MGIT-175, MGIT-160
func probeResponseCap(ctx context.Context, connect connectFunc, bytes int) (doctor.EchoReply, error) {
	cl, err := connect(ctx)
	if err != nil {
		return doctor.EchoReply{}, fmt.Errorf("no sandbox daemon reachable: %w", err)
	}
	e, ok := cl.(echoer)
	if !ok {
		return doctor.EchoReply{}, errors.New("this client cannot ask the daemon to echo")
	}
	out, err := e.Echo(ctx, bytes)
	if err != nil {
		return doctor.EchoReply{}, err
	}
	reply := doctor.EchoReply{Requested: bytes}
	if out.Refusal != "" {
		reply.Refusal = out.Refusal
		return reply, nil
	}
	if err := controlproto.VerifyEcho(out.Result); err != nil {
		reply.Detail = "the answer did not verify: " + err.Error()
		return reply, nil //nolint:nilerr // a failed verification is the FINDING, carried as data; only "could not ask" is an error
	}
	if out.Result.Bytes != bytes {
		reply.Detail = fmt.Sprintf("the answer is %d bytes, not the %d asked for", out.Result.Bytes, bytes)
		return reply, nil
	}
	reply.Intact = true
	return reply, nil
}

// inspectBaseCurrency reports which mgit composed this repository's guest base
// and which one is running now.
//
// The composing version is read from the base's own tree, where the content
// digest already covers it — so the answer cannot be forged without breaking
// the pin that boots it. A base with no marker returns "" and is reported as
// unknown, which the check treats as a failure rather than a pass.
// Refs: MGIT-174
func inspectBaseCurrency() (doctor.BaseIdentity, error) {
	none := doctor.BaseIdentity{}
	hostRoot, resolved, err := resolvePinnedBase()
	if err != nil {
		return none, err
	}
	// The base's identity comes from the lock, not the tree: the lock is what
	// boot verifies against, and its Source is the resolved reference — the
	// digest a moving tag pointed at when THIS host composed. Refs: MGIT-218
	entry, err := images.LookupEntry(hostRoot, defaultGuestBaseName)
	if err != nil {
		return none, fmt.Errorf("could not read the guest base's lock entry: %w", err)
	}
	id := doctor.BaseIdentity{Running: Version, SourceRef: entry.Source, BaseDigest: entry.Digest}
	// The base this build vouches for, for the base/release row. A build
	// without a record leaves it empty and that row says the comparison
	// cannot be made; a malformed record is a build defect the guestbase
	// package's own test catches before it ships. Refs: MGIT-219
	if rel, relErr := releaseBaseRecord(); relErr == nil {
		id.ReleaseRef = rel.Ref()
	}
	rec, readErr := guestbase.ReadComposedBy(resolved.RootfsPath)
	if errors.Is(readErr, guestbase.ErrComposedByUnknown) {
		// Not an inspection failure: we looked and it genuinely says nothing.
		// That distinction matters — "could not look" and "looked and found no
		// record" are different facts, and only the second is a finding.
		return id, nil
	}
	if readErr != nil {
		return none, readErr
	}
	id.Composed = rec.Version
	return id, nil
}

// probeGuestLocalhost reads the task guest's own name table and returns the
// line that maps localhost, or "" when nothing does.
//
// It READS /etc/hosts — the file internal/guestnet writes — rather than
// running a resolver. The property under test is "localhost resolves WITHOUT
// a DNS query", and `getent hosts` is a resolver: with mgit's own guest
// nsswitch of `hosts: files dns` it falls through to DNS on a miss, so on a
// sandbox whose egress reaches a resolver it passed a check whose whole point
// is that DNS is unavailable (MGIT-169). Reading the table is the direct
// question.
//
// Exit codes are distinguished, because a check that could not run must not
// read as the failure: exit 0 is an answer (parsed for a localhost entry);
// exit 1 with "No such file" is an answer too — no table at all IS the
// MGIT-159 condition; anything else (127 for a base without `cat`, a
// permission failure) is an error the caller reports as not-checked, with
// the exit code and stderr as the reason. Refs: MGIT-162, MGIT-159, MGIT-169
func probeGuestLocalhost(ctx context.Context, connect connectFunc, taskID string) (string, error) {
	if taskID == "" {
		return "", errors.New("no sandbox: this directory is not bound to a task worktree")
	}
	cl, err := connect(ctx)
	if err != nil {
		return "", fmt.Errorf("no sandbox daemon reachable: %w", err)
	}
	var out, errOut strings.Builder
	res, err := cl.Exec(ctx, taskID,
		model.ExecRequest{Command: []string{"cat", "/etc/hosts"}},
		&out, &errOut)
	if err != nil {
		return "", err
	}
	code := res.ExitCode
	switch {
	case code == 0:
		return guestnet.LocalhostEntry(out.String()), nil
	case code == 1 && strings.Contains(errOut.String(), "No such file"):
		return "", nil
	default:
		return "", fmt.Errorf("could not read the guest's name table: `cat /etc/hosts` exited %d: %s",
			code, strings.TrimSpace(errOut.String()))
	}
}
