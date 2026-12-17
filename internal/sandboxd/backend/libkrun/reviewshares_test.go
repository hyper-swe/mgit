package libkrun

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hyper-swe/mgit/internal/model"
)

// A review launch shares nothing the guest can write: not the lease and not
// the root. A developer launch keeps its writable worktree. The test follows
// a launch config the way a launch does — CreateVM, the spec across the child
// boundary, then context configuration — and lists every share the context
// was given, so a share added later has to be listed here too.
func TestLaunchShares_ReviewLaunchHasNoWritableShare(t *testing.T) {
	tests := []struct {
		name         string
		review       bool
		rootReadOnly bool
		want         []fakeShare
	}{
		{name: "review", review: true, rootReadOnly: true,
			want: []fakeShare{{tag: rootFSTag, readOnly: true}, {tag: "work", readOnly: true}}},
		{name: "review_asked_for_a_writable_root", review: true, rootReadOnly: false,
			want: []fakeShare{{tag: rootFSTag, readOnly: true}, {tag: "work", readOnly: true}}},
		{name: "developer", review: false, rootReadOnly: true,
			want: []fakeShare{{tag: rootFSTag, readOnly: true}, {tag: "work", readOnly: false}}},
		{name: "developer at review", review: false, rootReadOnly: true,
			want: []fakeShare{{tag: rootFSTag, readOnly: true}, {tag: "work", readOnly: false}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wt, priv := t.TempDir(), t.TempDir()
			for _, f := range []string{filepath.Join(wt, "evidence.json"), filepath.Join(wt, "attestation.json"), filepath.Join(priv, "HEAD")} {
				if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cfg := vmCfg(t, model.NetworkModeNone)
			cfg.WorktreePath, cfg.PrivateStorePath = wt, priv
			cfg.NoGuestRepo = true
			cfg.ReviewLease, cfg.RootfsReadOnly = tt.review, tt.rootReadOnly

			vm, err := testHypervisor(t, &fakeSpawner{}).CreateVM(cfg)
			if err != nil {
				t.Fatalf("CreateVM: %v", err)
			}
			kvm, ok := vm.(*krunVM)
			if !ok {
				t.Fatalf("CreateVM returned %T", vm)
			}
			// This test inspects the launch spec without starting the VM.
			t.Cleanup(func() { releaseLeaseStage(kvm.sealedStage) })
			var wire bytes.Buffer
			if err := kvm.spec.encode(&wire); err != nil {
				t.Fatal(err)
			}
			spec, err := decodeSpec(&wire)
			if err != nil {
				t.Fatalf("the child refused the spec: %v", err)
			}
			if tt.name == "developer at review" {
				// A developer may choose the same destination as a review.
				spec.WorktreePath = "/review"
			}
			api := &fakeKrun{}
			gc, err := newGuestCtx(api, spec, netDeps{auth: &stubAuthorizer{}})
			if err != nil {
				t.Fatalf("newGuestCtx: %v", err)
			}
			t.Cleanup(func() { _ = gc.Close() })

			wantDir := wt
			if tt.review || tt.name == "developer at review" {
				wantDir = "/review"
			}
			if api.workdir != wantDir {
				t.Errorf("VM working directory = %q, want %q", api.workdir, wantDir)
			}
			if !slices.Equal(api.shares, tt.want) {
				t.Errorf("shares = %+v, want %+v", api.shares, tt.want)
			}
		})
	}
}
