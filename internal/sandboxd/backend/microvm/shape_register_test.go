package microvm

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// Registration asks the backend about the base before anything boots, and gets
// the answer Launch would give. A base that cannot be resolved is not judged
// here: the launch reports that with its own reason. Refs: FEAT-3.347.12
func TestManager_CheckBootImage_GivesTheAnswerLaunchWouldGive(t *testing.T) {
	dir := t.TempDir()
	manager := func(images ImagePaths, resolveErr error) *Manager {
		mgr, err := NewManager(Config{
			Backend:    model.BackendKVM,
			WorkDir:    t.TempDir(),
			Resolve:    func(string) (ImagePaths, error) { return images, resolveErr },
			Hypervisor: &fakeHypervisor{},
			Logger:     slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})),
			Clock:      func() time.Time { return time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC) },
		})
		require.NoError(t, err)
		return mgr
	}
	check := func(mgr *Manager) error {
		var backend any = mgr
		checker, ok := backend.(interface{ CheckBootImage(string) error })
		require.True(t, ok, "the backend can be asked about a base before it boots")
		return checker.CheckBootImage(launchOpts("T-1", model.NetworkModeNone).ImageRef)
	}
	kernel, rootfs := filepath.Join(dir, "vmlinux"), filepath.Join(dir, "rootfs.ext4")
	require.NoError(t, os.WriteFile(kernel, []byte("kernel"), 0o600))
	require.NoError(t, os.WriteFile(rootfs, []byte("rootfs"), 0o600))

	mismatched := manager(ImagePaths{RootfsPath: dir}, nil)
	err := check(mismatched)
	require.ErrorIs(t, err, model.ErrGuestBaseUnbootable)
	_, launchErr := mismatched.Launch(context.Background(), launchOpts("T-1", model.NetworkModeNone))
	require.ErrorContains(t, launchErr, err.Error(), "one rule, one wording")

	assert.NoError(t, check(manager(ImagePaths{KernelPath: kernel, RootfsPath: rootfs}, nil)))
	assert.NoError(t, check(manager(ImagePaths{}, errors.New("no such image"))))
}
