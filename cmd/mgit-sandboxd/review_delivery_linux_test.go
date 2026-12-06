//go:build linux && cgo && libkrun && !vzf

package main

import (
	"log/slog"
	"testing"
	"time"

	"github.com/hyper-swe/mgit/internal/model"
)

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
