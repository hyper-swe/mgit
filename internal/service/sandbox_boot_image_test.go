package service

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// shapeJudgingManager is a backend that can say, before anything boots, whether
// it can boot a given guest base.
type shapeJudgingManager struct {
	*fakeSandboxManager
	refuse error
	asked  []string
}

func (m *shapeJudgingManager) CheckBootImage(imageRef string) error {
	m.asked = append(m.asked, imageRef)
	return m.refuse
}

// Registration boots nothing, so a base the backend cannot boot was accepted
// here and refused only at the first command. The refusal belongs where the
// operator asks for the sandbox, and it leaves nothing behind.
// Refs: FEAT-3.347.12
func TestRegister_BaseTheBackendCannotBoot_IsRefusedAndLeavesNothing(t *testing.T) {
	refusal := fmt.Errorf("%w: this backend boots a kernel + ext4 rootfs image", model.ErrGuestBaseUnbootable)
	mgr := &shapeJudgingManager{fakeSandboxManager: &fakeSandboxManager{}, refuse: refusal}
	events := &fakeEventAppender{}
	svc := newSvc(t, mgr, events)
	opts := regOpts("MGIT-3347", t.TempDir())

	info, err := svc.Register(context.Background(), opts)

	require.ErrorIs(t, err, model.ErrGuestBaseUnbootable)
	assert.ErrorContains(t, err, "kernel + ext4 rootfs image", "the backend's own reason must reach the operator")
	assert.Nil(t, info)
	assert.Equal(t, []string{opts.ImageRef}, mgr.asked, "the base that would be booted is the one judged")
	listed, lerr := svc.List(context.Background())
	require.NoError(t, lerr)
	assert.Empty(t, listed, "a refused registration must not leave a sandbox behind")

	// the task and worktree are still free once the pair can boot
	mgr.refuse = nil
	info, err = svc.Register(context.Background(), opts)
	require.NoError(t, err)
	require.NotNil(t, info)
}
