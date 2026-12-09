//go:build darwin && cgo && !vzf

package main

import (
	"log/slog"
	"testing"
	"time"

	"github.com/hyper-swe/mgit/internal/model"
)

// Read-only lease delivery is a Linux capability. The macOS factory declares
// none, even with its store provisioner wired and an eligible daemon identity.
func TestDarwinReviewDeliveryIsNotDeclared(t *testing.T) {
	manager, _, err := newHypervisorBackend(hypervisorDeps{
		repoRoot: t.TempDir(), workDir: t.TempDir(), logger: slog.Default(), clock: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := reviewRunnerConfig(manager, model.BackendLibkrun, 1000, 1001, -1, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LeaseDelivery != "" {
		t.Errorf("declared delivery = %q; want none on macOS", cfg.LeaseDelivery)
	}
}
