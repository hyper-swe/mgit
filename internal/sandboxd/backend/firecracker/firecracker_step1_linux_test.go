//go:build linux

package firecracker

import (
	"testing"

	"github.com/hyper-swe/mgit/internal/guestboot"
	"github.com/hyper-swe/mgit/internal/sandboxd/backend/microvm"
)

func TestDeveloperDiskAtReviewIsWritable(t *testing.T) {
	cfg := microvm.VMConfig{WorktreePath: "/review"}
	vm := buildConfig(cfg, vmPaths{}, "/state/work.ext4")
	if len(vm.Drives) != 3 || vm.Drives[2].IsReadOnly == nil || *vm.Drives[2].IsReadOnly {
		t.Fatal("developer work disk should remain writable")
	}
}

func TestStep1FirecrackerBootDestination(t *testing.T) {
	for _, tc := range []struct {
		review bool
		want   string
	}{{true, "/review"}, {false, "/host/source"}} {
		cfg := microvm.VMConfig{ReviewLease: tc.review, WorktreePath: "/host/source"}
		args := buildConfig(cfg, vmPaths{}, "/state/work.ext4").KernelArgs
		m := guestboot.ParseWorktreeMount(args)
		if m.Path != tc.want || m.Source != "/dev/vdc" || m.FSType != "ext4" {
			t.Errorf("review=%v: expected work disk at %q, got %+v", tc.review, tc.want, m)
		}
	}
}
