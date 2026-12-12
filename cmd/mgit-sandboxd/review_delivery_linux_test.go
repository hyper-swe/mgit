//go:build linux && cgo && libkrun && !vzf

package main

import (
	"log/slog"
	"testing"
	"time"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/sandboxd/backend/libkrun"
)

// A backend built without a private store provisioner has no staged lease to
// deliver, so it declares no delivery even for an eligible daemon identity.
func TestLinuxReviewDeliveryNeedsAStoreProvisioner(t *testing.T) {
	manager, err := libkrun.NewManager(libkrun.Config{
		WorkDir: t.TempDir(), Resolve: newImageResolver(t.TempDir(), time.Now),
		Logger: slog.Default(), Clock: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := reviewRunnerConfig(manager, model.BackendLibkrun, 1000, 1001, -1, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LeaseDelivery != "" {
		t.Errorf("declared delivery = %q; want none without a store provisioner", cfg.LeaseDelivery)
	}
}

// Check what the linked backend actually advertises, without launching a guest.
func TestLinuxReviewDeliveryDeclaration(t *testing.T) {
	manager, _, err := newHypervisorBackend(hypervisorDeps{
		repoRoot: t.TempDir(), workDir: t.TempDir(), logger: slog.Default(), clock: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		uid, gid int
		want     model.LeaseDelivery
	}{
		{"eligible daemon", 1000, 1001, model.LeaseDeliveryReadonlyCopy},
		{"root daemon", 0, 1001, ""},
		{"root group", 1000, 0, ""},
		{"reviewer owns daemon files", model.LibkrunReviewerUID, 1001, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := reviewRunnerConfig(manager, model.BackendLibkrun, tc.uid, tc.gid, -1, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.LeaseDelivery != tc.want {
				t.Errorf("declared delivery = %q; want %q", cfg.LeaseDelivery, tc.want)
			}
		})
	}
}
