package reviewsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hyper-swe/mgit/internal/controlproto"
	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/reviewprep"
)

// runMgr is a manager that records what the run asked of it. Execs carrying an
// environment are the reviewer's run (the nonce travels there); the rest are the
// seal step.
type runMgr struct {
	mu       sync.Mutex
	delivery model.LeaseDelivery
	noRecord bool
	backend  string
	launched []model.SandboxLaunchOptions
	execs    []model.ExecRequest
	removed  []string
	runRes   func(model.ExecRequest) (*model.ExecResult, error)
	sealRes  *model.ExecResult
}

func (m *runMgr) Launch(_ context.Context, o model.SandboxLaunchOptions) (*model.SandboxInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.launched = append(m.launched, o)
	if m.noRecord {
		return nil, nil
	}
	return &model.SandboxInfo{ID: "sb-run", Backend: m.backend, LeaseDelivery: m.delivery, WorktreePath: o.WorktreePath}, nil
}
func (m *runMgr) List(context.Context) ([]model.SandboxInfo, error) { return nil, nil }
func (m *runMgr) Exec(_ context.Context, _ string, r model.ExecRequest) (*model.ExecResult, error) {
	m.mu.Lock()
	m.execs = append(m.execs, r)
	m.mu.Unlock()
	if len(r.Env) == 0 {
		if m.sealRes != nil {
			return m.sealRes, nil
		}
		return &model.ExecResult{}, nil
	}
	if m.runRes != nil {
		return m.runRes(r)
	}
	return &model.ExecResult{Stdout: []byte("verdict")}, nil
}
func (m *runMgr) Stop(context.Context, string, bool) error { return nil }
func (m *runMgr) Remove(_ context.Context, id string, _ bool) error {
	m.mu.Lock()
	m.removed = append(m.removed, id)
	m.mu.Unlock()
	return nil
}
func (m *runMgr) Resolve(context.Context, string) (*model.SandboxInfo, error) { return nil, nil }

// recBindings records the order of what the run does around the seam.
type recBindings struct {
	err      error
	attached []AttachInput
	released int
}

func (b *recBindings) Attach(_ context.Context, in AttachInput) (func(context.Context) error, error) {
	b.attached = append(b.attached, in)
	rel := func(context.Context) error { b.released++; return nil }
	if b.err != nil {
		return rel, b.err // the contract: a release function on every path, an error included
	}
	return rel, nil
}

type runEnv struct {
	*env
	mgr  *runMgr
	args controlproto.ReviewRunArgs
}

// prepared prepares a lease through the real service and returns run arguments
// for it, with a fake manager behind the runner.
func prepared(t *testing.T) *runEnv {
	t.Helper()
	e := setup(t)
	raw, err := e.svc.PrepareReview(context.Background(), e.args)
	if err != nil {
		t.Fatal(err)
	}
	var att reviewprep.Attestation
	if err := json.Unmarshal(raw, &att); err != nil {
		t.Fatal(err)
	}
	m := &runMgr{backend: model.BackendKVM}
	e.svc.WithRunner(RunnerConfig{Manager: m, Backend: model.BackendKVM})
	return &runEnv{env: e, mgr: m, args: controlproto.ReviewRunArgs{
		Profile: e.args.Profile, Image: e.args.Image, MappingID: e.args.MappingID, BindingDigest: e.args.BindingDigest,
		BundleDigest: e.args.BundleDigest, Nonce: e.args.Nonce, Lease: att.Lease,
	}}
}

func (r *runEnv) run(t *testing.T) (*controlproto.ReviewResult, error) {
	t.Helper()
	raw, err := r.svc.RunReview(context.Background(), r.args)
	if err != nil {
		return nil, err
	}
	var res controlproto.ReviewResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	return &res, nil
}

func envelopeOf(t *testing.T, err error) *reviewprep.Error {
	t.Helper()
	var e *reviewprep.Error
	if !errors.As(err, &e) {
		t.Fatalf("want a refusal envelope, got %v", err)
	}
	return e
}

func usedRecords(t *testing.T, root string) int {
	t.Helper()
	ents, _ := os.ReadDir(filepath.Join(root, "review", "used"))
	return len(ents)
}

func TestRunReview_RunsTheMappedProgramAndReturnsWhatItProduced(t *testing.T) {
	r := prepared(t)
	res, err := r.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if res.Schema != controlproto.ReviewResultSchema || res.Lease != r.args.Lease || res.ExitCode != 0 || string(res.Stdout) != "verdict" {
		t.Fatalf("result %+v", res)
	}
	if len(r.mgr.launched) != 1 || r.mgr.launched[0].ImageRef != r.args.Image {
		t.Fatalf("launch %+v", r.mgr.launched)
	}
	// What ran is what the operator's mapping says, never anything of the caller's.
	run := r.mgr.execs[len(r.mgr.execs)-1].Command
	joined := strings.Join(run, " ")
	for _, want := range []string{"review-exec", "--sha256 " + strings.Repeat("e", 64), "-- /opt/r/bin/r --json"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("command %q lacks %q", joined, want)
		}
	}
	if len(r.mgr.removed) != 1 {
		t.Fatalf("the guest was not removed: %v", r.mgr.removed)
	}
	if usedRecords(t, r.root) != 1 {
		t.Fatal("the run left no record that the lease was used")
	}
}

func TestRunReview_TheReviewersOwnExitCodeIsReturnedAsData(t *testing.T) {
	r := prepared(t)
	r.mgr.runRes = func(model.ExecRequest) (*model.ExecResult, error) {
		return &model.ExecResult{ExitCode: 3, Stdout: []byte("o"), Stderr: []byte("e")}, nil
	}
	res, err := r.run(t)
	if err != nil || res.ExitCode != 3 || string(res.Stderr) != "e" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestRunReview_ASecondRunOfTheSameLeaseIsRefusedBeforeAnythingStarts(t *testing.T) {
	r := prepared(t)
	if _, err := r.run(t); err != nil {
		t.Fatal(err)
	}
	launches := len(r.mgr.launched)
	_, err := r.run(t)
	e := envelopeOf(t, err)
	if e.Code != reviewprep.CodeNonceReplayed || e.ReviewerStarted {
		t.Fatalf("envelope %+v", e)
	}
	if len(r.mgr.launched) != launches {
		t.Fatal("a replay launched a guest")
	}
}

// The consumption record is made durable before the guest is launched: the
// record is written, then flushed, then each directory on its path is flushed
// up to the host root (so its entry, and any directory just created for it,
// survive a power loss), and only then is a guest launched.
func TestRunReview_TheConsumptionRecordIsFlushedWithItsDirectoriesBeforeTheLaunch(t *testing.T) {
	r := prepared(t)
	var synced []string
	r.svc.syncFile = func(f *os.File) error {
		if len(r.mgr.launched) != 0 {
			t.Errorf("%s flushed after a guest was launched", f.Name())
		}
		if len(synced) == 0 {
			b, err := os.ReadFile(f.Name())
			if err != nil || len(b) != 65 {
				t.Errorf("the record was flushed before it was written: %q %v", b, err)
			}
		}
		synced = append(synced, f.Name())
		return nil
	}
	if _, err := r.run(t); err != nil {
		t.Fatal(err)
	}
	used := filepath.Join(r.root, "review", "used")
	entries, err := os.ReadDir(used)
	if err != nil || len(entries) != 1 {
		t.Fatalf("records %v %v", entries, err)
	}
	want := []string{filepath.Join(used, entries[0].Name()), used, filepath.Join(r.root, "review"), r.root}
	if !reflect.DeepEqual(synced, want) {
		t.Fatalf("flushed %q,\nwant %q (the record, then each directory up to the root, in that order)", synced, want)
	}
}

// A flush that fails stops the run before any guest: the record's durability is
// not confirmed, so nothing is launched, and the lease stays spent (fail closed).
func TestRunReview_AFlushThatFailsLaunchesNothing(t *testing.T) {
	for fail := 0; fail < 4; fail++ {
		r := prepared(t)
		n := 0
		r.svc.syncFile = func(*os.File) error {
			n++
			if n == fail+1 {
				return errors.New("flush failed")
			}
			return nil
		}
		_, err := r.run(t)
		e := envelopeOf(t, err)
		if e.Code != reviewprep.CodePolicyUnenforcable || e.ReviewerStarted || len(r.mgr.launched) != 0 {
			t.Fatalf("flush %d failing: envelope %+v launched=%d", fail, e, len(r.mgr.launched))
		}
		_, err = r.run(t)
		if e := envelopeOf(t, err); e.Code != reviewprep.CodeNonceReplayed {
			t.Fatalf("flush %d failing: a retry was not refused as spent: %+v", fail, e)
		}
	}
}

func TestRunReview_ARefusalBeforeTheNonceIsConsumedDoesNotConsumeIt(t *testing.T) {
	cases := map[string]struct {
		edit func(*runEnv)
		code string
	}{
		"unknown lease":    {func(r *runEnv) { r.args.Lease = strings.Repeat("a", 32) }, reviewprep.CodeBundleInvalid},
		"another nonce":    {func(r *runEnv) { r.args.Nonce = "nonce-ffffffffffffffff" }, reviewprep.CodeAttestationInvalid},
		"another binding":  {func(r *runEnv) { r.args.BindingDigest = strings.Repeat("c", 64) }, reviewprep.CodeAttestationInvalid},
		"another profile":  {func(r *runEnv) { r.args.Profile = "other/v1" }, reviewprep.CodeProfileUnavailable},
		"unknown mapping":  {func(r *runEnv) { r.args.MappingID = "nope" }, reviewprep.CodeMappingMismatch},
		"unattested image": {func(r *runEnv) { r.args.Image = "reviewer@sha256:" + strings.Repeat("2", 64) }, reviewprep.CodeAttestationInvalid},
	}
	for name, c := range cases {
		r := prepared(t)
		c.edit(r)
		_, err := r.run(t)
		e := envelopeOf(t, err)
		if e.Code != c.code || e.ReviewerStarted {
			t.Fatalf("%s: envelope %+v, want %s", name, e, c.code)
		}
		if usedRecords(t, r.root) != 0 || len(r.mgr.launched) != 0 {
			t.Fatalf("%s: consumed=%d launched=%d", name, usedRecords(t, r.root), len(r.mgr.launched))
		}
	}
}

func TestRunReview_AMappingChangedAfterPrepareIsRefused(t *testing.T) {
	r := prepared(t)
	m := reviewprep.Mapping{
		Schema: reviewprep.MapSchema, ID: "pi-v1", BindingSHA256: strings.Repeat("b", 64), ImageDigest: image,
		GuestEntrypoint: "/opt/r/bin/r", EntrypointSHA256: strings.Repeat("f", 64), Argv: []string{"--json"}, EgressPolicyID: "none",
	}
	writeJSON(t, filepath.Join(r.root, "review", "maps", "pi-v1.json"), m)
	_, err := r.run(t)
	e := envelopeOf(t, err)
	if e.Code != reviewprep.CodeMappingMismatch || usedRecords(t, r.root) != 0 || len(r.mgr.launched) != 0 {
		t.Fatalf("envelope %+v consumed=%d", e, usedRecords(t, r.root))
	}
}

func TestRunReview_ALeaseTamperedWithSinceItWasSealedIsRefused(t *testing.T) {
	r := prepared(t)
	p := filepath.Join(r.root, "review", "leases", r.args.Lease, "evidence.json")
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"citations":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o400); err != nil {
		t.Fatal(err)
	}
	_, err := r.run(t)
	e := envelopeOf(t, err)
	if e.Code != reviewprep.CodeAttestationInvalid || len(r.mgr.launched) != 0 {
		t.Fatalf("envelope %+v", e)
	}
}

func TestRunReview_WithoutAGuestBackendOrOnAShareBackendNothingStarts(t *testing.T) {
	r := prepared(t)
	r.svc.WithRunner(RunnerConfig{Manager: r.mgr, Backend: model.BackendLibkrun})
	_, err := r.run(t)
	if e := envelopeOf(t, err); e.Code != reviewprep.CodePolicyUnenforcable || len(r.mgr.launched) != 0 || usedRecords(t, r.root) != 0 {
		t.Fatalf("envelope %+v", e)
	}
	r2 := prepared(t)
	r2.svc.WithRunner(RunnerConfig{})
	_, err = r2.run(t)
	if e := envelopeOf(t, err); e.Code != reviewprep.CodeProfileUnavailable {
		t.Fatalf("envelope %+v", e)
	}
}

func TestRunReview_ATimeoutIsRefusedWithTheReviewerStartedAndTheGuestRemoved(t *testing.T) {
	r := prepared(t)
	r.mgr.runRes = func(model.ExecRequest) (*model.ExecResult, error) { return nil, context.DeadlineExceeded }
	_, err := r.run(t)
	e := envelopeOf(t, err)
	if e.Code != reviewprep.CodeRunTimeout || !e.ReviewerStarted || len(r.mgr.removed) != 1 {
		t.Fatalf("envelope %+v removed=%v", e, r.mgr.removed)
	}
}

// The limit is enforced at the limit: a reviewer that runs past it but would
// have finished soon after is refused with RUN_TIMEOUT, not returned as a result.
// The fake, like a backend that ignores the deadline, answers late with exit 0.
func TestRunReview_AReviewerThatOutrunsItsLimitIsRefusedEvenIfItFinishes(t *testing.T) {
	r := prepared(t)
	r.args.MaxSeconds = 1
	r.mgr.runRes = func(model.ExecRequest) (*model.ExecResult, error) {
		time.Sleep(2500 * time.Millisecond)
		return &model.ExecResult{Stdout: []byte("late")}, nil
	}
	raw, err := r.svc.RunReview(context.Background(), r.args)
	e := envelopeOf(t, err)
	if e.Code != reviewprep.CodeRunTimeout || !e.ReviewerStarted || raw != nil || len(r.mgr.removed) != 1 {
		t.Fatalf("envelope %+v raw=%q removed=%v", e, raw, r.mgr.removed)
	}
}

func TestRunReview_TooMuchOutputIsRefusedAndNoneOfItIsReturned(t *testing.T) {
	r := prepared(t)
	r.args.MaxOutputBytes = 10
	r.mgr.runRes = func(model.ExecRequest) (*model.ExecResult, error) {
		return &model.ExecResult{Stdout: []byte("123456"), Stderr: []byte("789012")}, nil
	}
	raw, err := r.svc.RunReview(context.Background(), r.args)
	e := envelopeOf(t, err)
	if e.Code != reviewprep.CodeOutputLimit || !e.ReviewerStarted || raw != nil || strings.Contains(e.Detail, "123456") {
		t.Fatalf("envelope %+v raw=%q", e, raw)
	}
	// Exactly at the cap is allowed.
	r2 := prepared(t)
	r2.args.MaxOutputBytes = 12
	r2.mgr.runRes = func(model.ExecRequest) (*model.ExecResult, error) {
		return &model.ExecResult{Stdout: []byte("123456"), Stderr: []byte("789012")}, nil
	}
	if _, err := r2.run(t); err != nil {
		t.Fatalf("output at the cap refused: %v", err)
	}
}

// The output cap is exact and the result at the cap is deliverable: through
// the run service's own encoder and the daemon's response encoder, output one
// byte under and exactly at the cap (default and maximum, split across stdout
// and stderr) is sent; one byte over is refused OUTPUT_LIMIT with the reviewer
// started, and that refusal is sendable too. Refs: MGIT-333, FEAT-3.347.1.6
func TestRunReview_OutputAtTheCapIsDeliveredAndOneByteOverIsRefused(t *testing.T) {
	for _, c := range []struct {
		name string
		arg  int64 // MaxOutputBytes as asked; 0 = the default
		cap  int64
	}{
		{"default", 0, controlproto.DefaultReviewOutputBytes},
		{"maximum", controlproto.MaxReviewOutputBytes, controlproto.MaxReviewOutputBytes},
	} {
		for _, total := range []int64{c.cap - 1, c.cap, c.cap + 1} {
			r := prepared(t)
			r.args.MaxOutputBytes = c.arg
			out, errb := total/2, total-total/2
			r.mgr.runRes = func(model.ExecRequest) (*model.ExecResult, error) {
				return &model.ExecResult{Stdout: bytes.Repeat([]byte{'o'}, int(out)), Stderr: bytes.Repeat([]byte{'e'}, int(errb))}, nil
			}
			raw, err := r.svc.RunReview(context.Background(), r.args)
			var resp controlproto.Response
			if total > c.cap {
				e := envelopeOf(t, err)
				if e.Code != reviewprep.CodeOutputLimit || !e.ReviewerStarted || raw != nil {
					t.Fatalf("%s cap+1: envelope %+v", c.name, e)
				}
				env, _ := json.Marshal(e)
				resp = controlproto.Response{ReviewRun: &controlproto.ReviewRunResult{Refusal: env}}
			} else {
				if err != nil {
					t.Fatalf("%s at %d of %d: %v", c.name, total, c.cap, err)
				}
				resp = controlproto.Response{ReviewRun: &controlproto.ReviewRunResult{Result: raw}}
			}
			if err := controlproto.WriteResponse(&bytes.Buffer{}, &resp); err != nil {
				t.Fatalf("%s at %d of %d: the daemon could not send the answer: %v", c.name, total, c.cap, err)
			}
		}
	}
}

func TestRunReview_TheLimitsDefaultAndAreHandedToTheGuest(t *testing.T) {
	r := prepared(t)
	if _, err := r.run(t); err != nil {
		t.Fatal(err)
	}
	if got := r.mgr.execs[len(r.mgr.execs)-1].Timeout; got != controlproto.DefaultReviewSeconds*1e9 {
		t.Fatalf("default limit %v", got)
	}
	r2 := prepared(t)
	r2.args.MaxSeconds = 7
	if _, err := r2.run(t); err != nil {
		t.Fatal(err)
	}
	if got := r2.mgr.execs[len(r2.mgr.execs)-1].Timeout; got != 7*1e9 {
		t.Fatalf("limit %v", got)
	}
}

func TestRunReview_ALauncherRefusalIsTheRunsRefusalWithTheReviewerNotStarted(t *testing.T) {
	r := prepared(t)
	r.mgr.runRes = func(req model.ExecRequest) (*model.ExecResult, error) {
		nonce := strings.TrimPrefix(req.Env[0], "MGIT_REVIEW_REFUSAL_NONCE=")
		env, _ := json.Marshal(map[string]any{"schema": "mgit.review-error/v1", "code": "HASH_MISMATCH", "phase": "launch",
			"reviewer_started": false, "detail": "d", "nonce": nonce})
		return &model.ExecResult{ExitCode: 70, Stderr: append(env, '\n')}, nil
	}
	_, err := r.run(t)
	if e := envelopeOf(t, err); e.Code != "HASH_MISMATCH" || e.ReviewerStarted || len(r.mgr.removed) != 1 {
		t.Fatalf("envelope %+v", e)
	}
}

func TestRunReview_ASealThatFailsRefusesBeforeTheReviewerAndRemovesTheGuest(t *testing.T) {
	r := prepared(t)
	r.mgr.sealRes = &model.ExecResult{ExitCode: 1, Stderr: []byte("did not take")}
	_, err := r.run(t)
	e := envelopeOf(t, err)
	if e.Code != reviewprep.CodePolicyUnenforcable || e.ReviewerStarted || len(r.mgr.removed) != 1 {
		t.Fatalf("envelope %+v removed=%v", e, r.mgr.removed)
	}
	for _, x := range r.mgr.execs {
		if len(x.Env) > 0 {
			t.Fatal("the reviewer ran after a failed seal")
		}
	}
}

func TestRunReview_TheBindingsAreAttachedAfterTheSealAndReleasedWhateverHappens(t *testing.T) {
	r := prepared(t)
	b := &recBindings{}
	r.svc.WithRunner(RunnerConfig{Manager: r.mgr, Backend: model.BackendKVM, Bindings: b})
	r.mgr.runRes = func(model.ExecRequest) (*model.ExecResult, error) { return nil, context.DeadlineExceeded }
	_, err := r.run(t)
	if envelopeOf(t, err).Code != reviewprep.CodeRunTimeout {
		t.Fatal(err)
	}
	if len(b.attached) != 1 || b.released != 1 {
		t.Fatalf("attached=%d released=%d", len(b.attached), b.released)
	}
	in := b.attached[0]
	if in.GuestID != "sb-run" || in.Mapping.ID != "pi-v1" || in.Attestation.Lease != r.args.Lease || in.Exec == nil {
		t.Fatalf("attach input %+v", in)
	}
}

// A refusal from Attach still has its release called, once: whatever Attach
// installed before it refused is taken down, the guest is removed, and the
// reviewer never starts.
func TestRunReview_ABindingsRefusalStopsTheRunBeforeTheReviewer(t *testing.T) {
	r := prepared(t)
	b := &recBindings{err: reviewprep.Refuse(reviewprep.CodePolicyUnenforcable, "no credential slot")}
	r.svc.WithRunner(RunnerConfig{Manager: r.mgr, Backend: model.BackendKVM, Bindings: b})
	_, err := r.run(t)
	e := envelopeOf(t, err)
	if e.Code != reviewprep.CodePolicyUnenforcable || e.ReviewerStarted || b.released != 1 || len(r.mgr.removed) != 1 {
		t.Fatalf("envelope %+v released=%d", e, b.released)
	}
	for _, x := range r.mgr.execs {
		if len(x.Env) > 0 {
			t.Fatal("the reviewer ran after bindings refused")
		}
	}
}

func TestRunReview_ByDefaultAMappingThatNeedsACredentialIsRefused(t *testing.T) {
	r := prepared(t)
	m := reviewprep.Mapping{
		Schema: reviewprep.MapSchema, ID: "pi-v1", BindingSHA256: strings.Repeat("b", 64), ImageDigest: image,
		GuestEntrypoint: "/opt/r/bin/r", EntrypointSHA256: strings.Repeat("e", 64), Argv: []string{"--json"},
		EgressPolicyID: "none", CredentialRef: "cred-1",
	}
	writeJSON(t, filepath.Join(r.root, "review", "maps", "pi-v1.json"), m)
	_, err := r.run(t)
	// The attestation was made without a credential, so the changed mapping is
	// caught first; a mapping that asks for one from the start is refused too.
	if envelopeOf(t, err).Code != reviewprep.CodeMappingMismatch {
		t.Fatal(err)
	}
}

// A caller that loses its connection cannot know whether the daemon consumed the
// lease. The guarantee is at most one run per lease: a disconnect before the
// consumption leaves the lease unspent, so a retry is the first run; one after it
// leaves it spent, so a retry is refused and never starts a second review.
func TestRunReview_ADisconnectBeforeTheNonceIsConsumedLeavesTheLeaseUnspent(t *testing.T) {
	r := prepared(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := r.svc.RunReview(ctx, r.args)
	var e *reviewprep.Error
	if err == nil || errors.As(err, &e) {
		t.Fatalf("a canceled request must fail as an ordinary error, got %v", err)
	}
	if usedRecords(t, r.root) != 0 || len(r.mgr.launched) != 0 {
		t.Fatalf("consumed=%d launched=%d", usedRecords(t, r.root), len(r.mgr.launched))
	}
	if _, err := r.run(t); err != nil {
		t.Fatalf("the retry was not the first run: %v", err)
	}
}

func TestRunReview_ADisconnectAfterTheNonceIsConsumedSpendsTheLeaseAndARetryIsRefused(t *testing.T) {
	r := prepared(t)
	ctx, cancel := context.WithCancel(context.Background())
	r.mgr.runRes = func(model.ExecRequest) (*model.ExecResult, error) {
		cancel() // the caller goes away while the reviewer runs
		return nil, context.Canceled
	}
	_, err := r.svc.RunReview(ctx, r.args)
	if err == nil {
		t.Fatal("a run whose caller went away reported success")
	}
	if len(r.mgr.removed) != 1 {
		t.Fatalf("the guest was not removed after the disconnect: %v", r.mgr.removed)
	}
	launches := len(r.mgr.launched)
	_, err = r.run(t)
	if e := envelopeOf(t, err); e.Code != reviewprep.CodeNonceReplayed {
		t.Fatalf("retry envelope %+v", e)
	}
	if len(r.mgr.launched) != launches {
		t.Fatal("a retry after a disconnect started the review again")
	}
}

// The caller can go away between the first look at it and the consumption of the
// nonce (while the mapping is being read, say). That last look is what keeps the
// lease unspent, so it is tested on its own: the cancellation happens after the
// run began and before anything is consumed.
func TestRunReview_ACallerGoneJustBeforeConsumptionSpendsNothing(t *testing.T) {
	r := prepared(t)
	ctx, cancel := context.WithCancel(context.Background())
	r.svc.WithMapLoader(func(root, id string) (*reviewprep.Mapping, error) {
		m, err := loadMapFromDisk(root, id)
		cancel() // gone after the mapping was read
		return m, err
	})
	_, err := r.svc.RunReview(ctx, r.args)
	var e *reviewprep.Error
	if err == nil || errors.As(err, &e) {
		t.Fatalf("a canceled request must fail as an ordinary error, got %v", err)
	}
	if usedRecords(t, r.root) != 0 || len(r.mgr.launched) != 0 {
		t.Fatalf("consumed=%d launched=%d", usedRecords(t, r.root), len(r.mgr.launched))
	}
}

// The lease is checked against the clock at run time: one that was valid when it
// was prepared is refused once its attestation has expired.
func TestRunReview_AnExpiredAttestationIsRefusedAtRunTime(t *testing.T) {
	r := prepared(t)
	r.svc.now = func() time.Time { return now.Add(time.Hour) }
	_, err := r.run(t)
	e := envelopeOf(t, err)
	if e.Code != reviewprep.CodeAttestationInvalid || usedRecords(t, r.root) != 0 || len(r.mgr.launched) != 0 {
		t.Fatalf("envelope %+v consumed=%d", e, usedRecords(t, r.root))
	}
}

func TestReviewDeliveryContract(t *testing.T) {
	const copyDelivery = model.LeaseDeliveryReadonlyCopy
	for _, tc := range []struct {
		name                string
		declared, actual    model.LeaseDelivery
		wantLaunch, wantRun bool
	}{
		{"verified copy", copyDelivery, copyDelivery, true, true},
		{"missing declaration", "", copyDelivery, false, false},
		{"missing launch evidence", copyDelivery, "", true, false},
		{"different launch evidence", copyDelivery, model.LeaseDeliveryLaunchImage, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := prepared(t)
			r.mgr.backend, r.mgr.delivery = model.BackendLibkrun, tc.actual
			r.svc.WithRunner(RunnerConfig{Manager: r.mgr, Backend: r.mgr.backend, LeaseDelivery: tc.declared})
			result, err := r.run(t)
			if tc.wantRun {
				if err != nil {
					t.Fatalf("verified delivery refused: %v", err)
				}
				if result.ExitCode != 0 || string(result.Stdout) != "verdict" {
					t.Fatalf("unexpected reviewer result: %+v", result)
				}
				found := false
				for _, call := range r.mgr.execs {
					if strings.Contains(strings.Join(call.Command, " "), "review-seal --delivery readonly-copy ") {
						found = true
					}
				}
				if !found {
					t.Fatal("review did not seal the declared delivery")
				}
			} else {
				e := envelopeOf(t, err)
				if e.Code != reviewprep.CodePolicyUnenforcable || e.ReviewerStarted || len(r.mgr.execs) != 0 {
					t.Fatalf("unexpected refusal or guest execution: %+v", e)
				}
			}
			if (len(r.mgr.launched) == 1) != tc.wantLaunch || len(r.mgr.removed) != len(r.mgr.launched) {
				t.Fatalf("launches %d removals %d", len(r.mgr.launched), len(r.mgr.removed))
			}
		})
	}
}

func TestReviewDeliveryLaunchRecord(t *testing.T) {
	const image, copyMode = model.LeaseDeliveryLaunchImage, model.LeaseDeliveryReadonlyCopy
	const kvm, other = model.BackendKVM, model.BackendLibkrun
	for _, tc := range []struct {
		name, configured, reported string
		declared, actual           model.LeaseDelivery
		noRecord, wantRun          bool
		launches, removals         int
	}{
		{"explicit launch image", kvm, kvm, image, image, false, true, 1, 1},
		{"KVM declares a copy", kvm, kvm, copyMode, copyMode, false, false, 0, 0},
		{"unnamed backend", "", other, copyMode, copyMode, false, false, 0, 0},
		{"unexpected KVM copy", kvm, kvm, "", copyMode, false, false, 1, 1},
		{"different backend with matching delivery", other, kvm, copyMode, copyMode, false, false, 1, 1},
		{"missing record", other, other, copyMode, copyMode, true, false, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := prepared(t)
			r.mgr.backend, r.mgr.delivery, r.mgr.noRecord = tc.reported, tc.actual, tc.noRecord
			r.svc.WithRunner(RunnerConfig{Manager: r.mgr, Backend: tc.configured, LeaseDelivery: tc.declared})
			result, err := r.run(t)
			if tc.wantRun {
				if err != nil || result == nil || result.ExitCode != 0 || string(result.Stdout) != "verdict" {
					t.Fatalf("got result %+v, err %v", result, err)
				}
			} else {
				e := envelopeOf(t, err)
				if e.Code != reviewprep.CodePolicyUnenforcable || e.ReviewerStarted || len(r.mgr.execs) != 0 {
					t.Fatalf("unexpected refusal %+v or execs %d", e, len(r.mgr.execs))
				}
			}
			if len(r.mgr.launched) != tc.launches || len(r.mgr.removed) != tc.removals {
				t.Fatalf("launches %d, removals %v", len(r.mgr.launched), r.mgr.removed)
			}
			if tc.removals == 1 && r.mgr.removed[0] != "sb-run" {
				t.Fatalf("removed a different guest: %v", r.mgr.removed)
			}
		})
	}
}
