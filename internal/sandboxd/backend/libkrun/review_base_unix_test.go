//go:build linux || darwin

package libkrun

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/hyper-swe/mgit/internal/model"
)

// The grant is made at launch, so a base composed before this release is
// granted too. Only a review launch makes it. Refs: FEAT-3.347.1.13
func TestCreateVM_AReviewLaunchGrantsTheDaemonGroupTheBase(t *testing.T) {
	if os.Getuid() <= 0 || os.Getgid() <= 0 {
		t.Skip("a root daemon grants nothing")
	}
	for _, review := range []bool{true, false} {
		cfg := vmCfg(t, model.NetworkModeNone)
		cfg.ReviewLease, cfg.NoGuestRepo, cfg.WorktreePath = review, true, t.TempDir()
		// A review lease is two files, delivered through private staging.
		cfg.PrivateStorePath = t.TempDir()
		for _, name := range []string{"attestation.json", "evidence.json"} {
			if err := os.WriteFile(filepath.Join(cfg.WorktreePath, name), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chmod(cfg.RootfsPath, 0o700); err != nil { //nolint:gosec // G302: a directory, owner only
			t.Fatal(err)
		}
		if _, err := testHypervisor(t, &fakeSpawner{}).CreateVM(cfg); err != nil {
			t.Fatalf("review=%v: %v", review, err)
		}
		info, err := os.Stat(cfg.RootfsPath)
		if err != nil {
			t.Fatal(err)
		}
		want := os.FileMode(0o700)
		if review {
			want = 0o750
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("review=%v: base mode %o, want %o", review, got, want)
		}
	}
}

// A launch the grant refuses must not leave the review's staging directory
// sealed: the daemon needs owner write permission to remove it. Refs: FEAT-3.347.1.12.1
func TestCreateVM_AReviewLaunchTheGrantRefusesReleasesTheStage(t *testing.T) {
	if os.Getuid() <= 0 || os.Getgid() <= 0 {
		t.Skip("a root daemon grants nothing")
	}
	cfg := vmCfg(t, model.NetworkModeNone)
	cfg.ReviewLease, cfg.NoGuestRepo, cfg.WorktreePath = true, true, t.TempDir()
	cfg.PrivateStorePath = t.TempDir()
	for _, name := range []string{"attestation.json", "evidence.json"} {
		if err := os.WriteFile(filepath.Join(cfg.WorktreePath, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A base whose user list already names the reviewer's id is refused.
	etc := filepath.Join(cfg.RootfsPath, "etc")
	if err := os.MkdirAll(etc, 0o755); err != nil { //nolint:gosec // G301: a test base directory
		t.Fatal(err)
	}
	passwd := "reviewer:x:" + strconv.Itoa(model.LibkrunReviewerUID) + ":1000::/:/bin/false\n"
	if err := os.WriteFile(filepath.Join(etc, "passwd"), []byte(passwd), 0o644); err != nil { //nolint:gosec // G306: a test base file
		t.Fatal(err)
	}
	stage := filepath.Join(cfg.StateDir, stagingDirName)
	t.Cleanup(func() { _ = os.Chmod(stage, 0o700) }) //nolint:gosec // G302: restore access for cleanup
	if _, err := testHypervisor(t, &fakeSpawner{}).CreateVM(cfg); err == nil {
		t.Fatal("CreateVM: a base naming the reviewer's id was accepted")
	}
	info, err := os.Stat(stage)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Errorf("staging directory after a refused grant: mode %o, want 0700", got)
	}
}
