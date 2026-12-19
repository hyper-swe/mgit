package reviewguest_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hyper-swe/mgit/internal/controlproto"
	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/reviewguest"
	"github.com/hyper-swe/mgit/internal/reviewprep"
	"github.com/hyper-swe/mgit/internal/sandboxd/attest"
	"github.com/hyper-swe/mgit/internal/sandboxd/quarantine"
	"github.com/hyper-swe/mgit/internal/sandboxd/reviewsvc"
)

// sealedLease has the review service of a daemon whose host root is root seal
// a lease, and returns what OpenLease needs to open it.
func sealedLease(t *testing.T, root string) (reviewprep.Attestation, reviewprep.Request, ed25519.PublicKey, time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	if err := attest.GenerateKey(context.Background(), root, noAudit{}); err != nil {
		t.Fatal(err)
	}
	const image = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	m := reviewprep.Mapping{
		Schema: reviewprep.MapSchema, ID: "pi-v1", BindingSHA256: strings.Repeat("b", 64), ImageDigest: image,
		GuestEntrypoint: "/opt/r/bin/r", EntrypointSHA256: strings.Repeat("e", 64), Argv: []string{"--json"}, EgressPolicyID: "none",
	}
	mp := filepath.Join(root, "review", "maps", "pi-v1.json")
	if err := os.MkdirAll(filepath.Dir(mp), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(m)
	if err := os.WriteFile(mp, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	ev := []byte(`{"citations":[{"n":1}]}`)
	bundle := t.TempDir()
	if err := os.WriteFile(filepath.Join(bundle, "evidence.json"), ev, 0o600); err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(ev)
	svc, err := reviewsvc.New(root, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	args := controlproto.ReviewPrepareArgs{
		Profile: reviewprep.Profile, Image: "reviewer@" + image, MappingID: "pi-v1", BindingDigest: strings.Repeat("b", 64),
		BundleDir: bundle, BundleDigest: hex.EncodeToString(h[:]), Nonce: "nonce-0123456789abcdef",
	}
	svc.WithRunner(reviewsvc.RunnerConfig{Manager: &prepareOnlyManager{}, Backend: model.BackendKVM})
	attRaw, err := svc.PrepareReview(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	var att reviewprep.Attestation
	if err := json.Unmarshal(attRaw, &att); err != nil {
		t.Fatal(err)
	}
	priv, err := attest.LoadSigningKey(root)
	if err != nil {
		t.Fatal(err)
	}
	req := reviewprep.Request{Profile: args.Profile, Image: args.Image, MappingID: args.MappingID,
		BindingDigest: args.BindingDigest, BundleDigest: args.BundleDigest, Nonce: args.Nonce}
	return att, req, priv.Public().(ed25519.PublicKey), now.Add(time.Second)
}

// A review lease is never sealed inside the repository's shared store. The
// daemon's host root is <repo>/.mgit/sandbox, so a lease at <host root>/review/
// leases/<id> sat inside <repo>/.mgit, and the launch check (SEC-03) refused
// the review guest before it existed: "the mounted worktree ... is inside the
// shared store" (box, libkrun, 2026-12-01). The check has no exception, so the
// lease lives elsewhere; the sealing side and OpenLease must agree on where,
// and the directory they name must pass the very check the launch asks.
// Refs: FEAT-3.347.1.10, SEC-03
func TestAReviewLeaseSealedInTheDaemonsLayoutIsOutsideTheSharedStoreAndOpens(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("HOME", cache)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(cache, "xdg"))
	repo := t.TempDir()
	shared := filepath.Join(repo, ".mgit")
	root := filepath.Join(shared, "sandbox") // as the daemon lays it out
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	att, req, pub, at := sealedLease(t, root)

	l, err := reviewguest.OpenLease(root, att.Lease, req, pub, at)
	if err != nil {
		t.Fatalf("the lease the service sealed did not open: %v", err)
	}
	if err := quarantine.CheckSharedStore(l.Dir(), shared); err != nil {
		t.Fatalf("the lease directory %s is refused by the launch check: %v", l.Dir(), err)
	}
	if _, err := os.Stat(filepath.Join(root, "review", "leases", att.Lease)); err == nil {
		t.Errorf("a lease was also left under the host root, inside the store")
	}
}

// Outside a .mgit directory the layout is what it always was; inside one the
// store is elsewhere, the same for the same host root, and different for another.
func TestLeaseStoreKeepsTheLayoutOutsideAStoreAndMovesItInsideOne(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	plainRoot := t.TempDir()
	got, err := reviewguest.LeaseStore(plainRoot)
	if err != nil || got != filepath.Join(plainRoot, "review", "leases") {
		t.Fatalf("outside a store: %q, %v", got, err)
	}
	in := filepath.Join(t.TempDir(), ".mgit", "sandbox")
	a, err := reviewguest.LeaseStore(in)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(a, filepath.Dir(in)) {
		t.Errorf("a lease store inside the shared store: %s", a)
	}
	b, _ := reviewguest.LeaseStore(in)
	other, _ := reviewguest.LeaseStore(filepath.Join(t.TempDir(), ".mgit", "sandbox"))
	if a != b || a == other {
		t.Errorf("the store is not a function of the host root: %s %s %s", a, b, other)
	}
	if _, err := reviewguest.LeaseStore("relative/.mgit/sandbox"); err == nil {
		t.Errorf("a relative host root was accepted")
	}
}
