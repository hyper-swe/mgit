package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/controlproto"
	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/reviewprep"
	"github.com/hyper-swe/mgit/internal/sandboxd/attest"
	"github.com/hyper-swe/mgit/internal/sandboxd/reviewsvc"
)

// reviewKVM stands in for a KVM backend: it records the launches.
type reviewKVM struct {
	nopManager
	launched []model.SandboxLaunchOptions
}

func (m *reviewKVM) Launch(_ context.Context, o model.SandboxLaunchOptions) (*model.SandboxInfo, error) {
	m.launched = append(m.launched, o)
	return &model.SandboxInfo{ID: "sb-review", Backend: model.BackendKVM, WorktreePath: o.WorktreePath}, nil
}

// reviewStack records which guests the host egress stack was started for.
type reviewStack struct{ started, stopped []string }

func (s *reviewStack) StartEgress(_ context.Context, info model.SandboxInfo) error {
	s.started = append(s.started, info.ID)
	return nil
}
func (s *reviewStack) StopEgress(id string)                              { s.stopped = append(s.stopped, id) }
func (s *reviewStack) AllowEgress(context.Context, string, string) error { return nil }
func (s *reviewStack) RevokeAll(string)                                  {}

type acceptingBindings struct{ offeredGrant bool }

func (b *acceptingBindings) Attach(_ context.Context, in reviewsvc.AttachInput) (func(context.Context) error, error) {
	b.offeredGrant = in.AllowEgress != nil
	return func(context.Context) error { return nil }, nil
}

type noKeyAudit struct{}

func (noKeyAudit) RecordKeyChange(context.Context, string) error { return nil }

// runReviewWithWiring prepares a review whose mapping names an egress policy,
// configures the runner as the daemon does, hands the daemon's egress wiring to
// serveReviewEgress, and runs the review.
func runReviewWithWiring(t *testing.T, wired egressWiring) (*reviewKVM, *acceptingBindings) {
	t.Helper()
	enforced := reviewprep.WriteDenialEnforced
	reviewprep.WriteDenialEnforced = true
	t.Cleanup(func() { reviewprep.WriteDenialEnforced = enforced })
	ctx := context.Background()
	const image = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	hostRoot := t.TempDir()
	require.NoError(t, attest.GenerateKey(ctx, hostRoot, noKeyAudit{}))
	mapping, err := json.Marshal(reviewprep.Mapping{
		Schema: reviewprep.MapSchema, ID: "net-v1", BindingSHA256: strings.Repeat("b", 64), ImageDigest: image,
		GuestEntrypoint: "/opt/r/bin/r", EntrypointSHA256: strings.Repeat("e", 64), Argv: []string{"--json"}, EgressPolicyID: "allow-docs",
	})
	require.NoError(t, err)
	maps := filepath.Join(hostRoot, "review", "maps")
	require.NoError(t, os.MkdirAll(maps, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(maps, "net-v1.json"), mapping, 0o600))
	bundle := t.TempDir()
	evidence := []byte(`{"citations":[]}`)
	require.NoError(t, os.WriteFile(filepath.Join(bundle, "evidence.json"), evidence, 0o600))
	digest := sha256.Sum256(evidence)

	svc, err := reviewsvc.New(hostRoot, func() time.Time { return time.Unix(1_700_000_000, 0).UTC() })
	require.NoError(t, err)
	// Prepare with a stack, then exercise the wiring available at run time.
	svc.WithRunner(reviewsvc.RunnerConfig{Manager: &reviewKVM{}, Backend: model.BackendKVM, Egress: &reviewStack{}})
	prepared, err := svc.PrepareReview(ctx, controlproto.ReviewPrepareArgs{
		Profile: reviewprep.Profile, Image: "reviewer@" + image, MappingID: "net-v1", BindingDigest: strings.Repeat("b", 64),
		BundleDir: bundle, BundleDigest: hex.EncodeToString(digest[:]), Nonce: "nonce-0123456789abcdef",
	})
	require.NoError(t, err)
	var attestation reviewprep.Attestation
	require.NoError(t, json.Unmarshal(prepared, &attestation))

	guest, bindings := &reviewKVM{}, &acceptingBindings{}
	cfg := reviewsvc.RunnerConfig{Manager: guest, Backend: model.BackendKVM, Bindings: bindings}
	svc.WithRunner(cfg)
	serveReviewEgress(svc, cfg, wired)

	_, err = svc.RunReview(ctx, controlproto.ReviewRunArgs{
		Profile: reviewprep.Profile, Image: "reviewer@" + image, MappingID: "net-v1", BindingDigest: strings.Repeat("b", 64),
		BundleDigest: hex.EncodeToString(digest[:]), Nonce: "nonce-0123456789abcdef", Lease: attestation.Lease,
	})
	require.NoError(t, err)
	require.Len(t, guest.launched, 1)
	return guest, bindings
}

// The daemon gives its review runner the host egress stack it wired: a review
// whose mapping names an egress policy launches in allowlist mode, behind that
// stack, and its bindings can grant. Refs: MGIT-344
func TestServeReviewEgress_TheReviewRunnerUsesTheDaemonsStack(t *testing.T) {
	stack := &reviewStack{}

	guest, bindings := runReviewWithWiring(t, egressWiring{Review: stack})

	assert.Equal(t, model.NetworkModeAllowlist, guest.launched[0].Network.Mode)
	assert.Equal(t, []string{"sb-review"}, stack.started)
	assert.Equal(t, []string{"sb-review"}, stack.stopped)
	assert.True(t, bindings.offeredGrant)
}

// A build with no host stack leaves the review guest without a network.
// Refs: MGIT-344
func TestServeReviewEgress_WithNoStackTheReviewGuestHasNoNetwork(t *testing.T) {
	guest, bindings := runReviewWithWiring(t, egressWiring{})

	assert.Equal(t, model.NetworkModeNone, guest.launched[0].Network.Mode)
	assert.False(t, bindings.offeredGrant)
}

// A daemon that serves no review run has nothing to wire. Refs: MGIT-344
func TestServeReviewEgress_NoReviewServiceIsLeftAlone(t *testing.T) {
	assert.NotPanics(t, func() {
		serveReviewEgress(nil, reviewsvc.RunnerConfig{}, egressWiring{Review: &reviewStack{}})
	})
}

// run starts a daemon, which no unit test can drive as far as a review on a
// real guest. This reads its source: it must hand the review service, the
// runner's config and the wired egress stack to serveReviewEgress.
// Refs: MGIT-344
func TestRun_HandsTheWiredEgressStackToTheReviewRunner(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	require.NoError(t, err)
	var calls []string
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "run" {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok && types.ExprString(call.Fun) == "serveReviewEgress" {
				args := make([]string, 0, len(call.Args))
				for _, arg := range call.Args {
					args = append(args, types.ExprString(arg))
				}
				calls = append(calls, strings.Join(args, ", "))
			}
			return true
		})
	}
	assert.Equal(t, []string{"reviewSvc, reviewCfg, egressWired"}, calls)
}
