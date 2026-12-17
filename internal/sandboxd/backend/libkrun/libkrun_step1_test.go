package libkrun

import (
	"testing"

	"github.com/hyper-swe/mgit/internal/guestboot"
	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/sandboxd/backend/microvm"
)

func TestStep1BootDestination(t *testing.T) {
	for _, tc := range []struct {
		review bool
		want   string
	}{{true, "/review"}, {false, "/host/source"}} {
		cfg := microvm.VMConfig{SandboxID: "s1", NetworkMode: model.NetworkModeNone,
			ReviewLease: tc.review, WorktreePath: "/host/source", WorktreeTag: "work"}
		m := guestboot.ParseWorktreeMount(bootTokensFrom(t, guestEnv(cfg)))
		if m.Path != tc.want || m.Source != "work" || m.FSType != "virtiofs" {
			t.Errorf("review=%v: expected work at %q, got %+v", tc.review, tc.want, m)
		}
	}
}
