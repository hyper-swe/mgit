package reviewsvc

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hyper-swe/mgit/internal/controlproto"
	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/reviewprep"
)

func TestStep1PrepareCapability(t *testing.T) {
	for _, tc := range []struct {
		name                                 string
		runner, delivery, hosted, controller bool
		want                                 string
	}{
		{"no-runner", false, false, false, false, reviewprep.CodeProfileUnavailable},
		{"undeclared-delivery", true, false, false, false, reviewprep.CodePolicyUnenforcable},
		{"missing-controller", true, true, true, false, reviewprep.CodePolicyUnenforcable},
		{"offline", true, true, false, false, ""},
		{"controller-present", true, true, true, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := setup(t)
			mgr := &runMgr{backend: model.BackendLibkrun}
			cfg := RunnerConfig{Manager: mgr, Backend: mgr.backend}
			if tc.delivery {
				cfg.LeaseDelivery = model.LeaseDeliveryReadonlyCopy
			}
			if tc.controller {
				cfg.Egress = &svcEgress{}
			}
			if tc.runner {
				e.svc.WithRunner(cfg)
			} else {
				e.svc.WithRunner(RunnerConfig{})
			}
			if tc.hosted {
				m, err := e.svc.loadMap(e.args.MappingID)
				if err != nil {
					t.Fatal(err)
				}
				m.EgressPolicyID = "host:example.org"
				writeJSON(t, filepath.Join(e.root, "review", "maps", "pi-v1.json"), m)
			}
			raw, err := e.svc.PrepareReview(context.Background(), e.args)
			if len(mgr.launched) != 0 {
				t.Fatal("prepare launched a guest")
			}
			if tc.want == "" {
				var a reviewprep.Attestation
				if err != nil || json.Unmarshal(raw, &a) != nil || len(a.Signature) == 0 || len(leases(t, e.root)) != 1 {
					t.Fatalf("supported prepare did not sign and seal: %v", err)
				}
				return
			}
			if err == nil || len(raw) != 0 || len(leases(t, e.root)) != 0 || code(t, err) != tc.want {
				t.Errorf("want %s without attestation or lease, got %v, bytes=%d leases=%v", tc.want, err, len(raw), leases(t, e.root))
			}
			if err != nil {
				refusal := envelopeOf(t, err)
				if refusal.Schema != "mgit.review-error/v1" || refusal.Phase != "prepare" || refusal.ReviewerStarted {
					t.Errorf("wrong prepare refusal: %+v", *refusal)
				}
			}
			// A missing signer produces ATTESTATION_INVALID at the signing
			// boundary. Capability refusals must precede that boundary.
			e.svc.signer = nil
			_, err = e.svc.PrepareReview(context.Background(), e.args)
			if got := code(t, err); got != tc.want {
				t.Errorf("reached signing boundary: got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestStep1LeasePaths(t *testing.T) {
	for _, backend := range []string{model.BackendLibkrun, model.BackendKVM} {
		t.Run(backend, func(t *testing.T) {
			e := setup(t)
			m := &runMgr{backend: backend}
			if backend == model.BackendLibkrun {
				m.delivery = model.LeaseDeliveryReadonlyCopy
			}
			e.svc.WithRunner(RunnerConfig{Manager: m, Backend: backend, LeaseDelivery: m.delivery})
			raw, err := e.svc.PrepareReview(context.Background(), e.args)
			if err != nil {
				t.Fatal(err)
			}
			var a reviewprep.Attestation
			if err := json.Unmarshal(raw, &a); err != nil {
				t.Fatal(err)
			}
			if a.Cwd != "/review" || a.Lease == "" {
				t.Fatal("unexpected lease or working directory")
			}
			_, err = e.svc.RunReview(context.Background(), controlproto.ReviewRunArgs{
				Profile: e.args.Profile, Image: e.args.Image, MappingID: e.args.MappingID,
				BindingDigest: e.args.BindingDigest, BundleDigest: e.args.BundleDigest,
				Nonce: e.args.Nonce, Lease: a.Lease,
			})
			if err != nil {
				t.Fatal(err)
			}
			host := filepath.Join(e.root, "review", "leases", a.Lease)
			if len(m.launched) != 1 || !m.launched[0].ReviewLease || m.launched[0].WorktreePath != host {
				t.Fatal("host staging source changed")
			}
			if len(m.execs) != 2 {
				t.Fatalf("want seal and exec, got %d commands", len(m.execs))
			}
			seal, run := m.execs[0].Command, m.execs[1]
			if !slices.Contains(seal, "--readonly-mount") {
				t.Errorf("missing final mount request: %v", seal)
			}
			if !slices.Contains(seal, "review-seal") || seal[len(seal)-1] != "/review" {
				t.Errorf("wrong seal destination: %v", seal)
			}
			i := slices.Index(run.Command, "--dir")
			if run.Dir != "/review" || i < 0 || i+1 >= len(run.Command) || run.Command[i+1] != "/review" {
				t.Errorf("wrong exec paths: %q %v", run.Dir, run.Command)
			}
		})
	}
}
