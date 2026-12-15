package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/agentadapter"
	"github.com/hyper-swe/mgit/internal/model"
)

// A sandbox the daemon itself takes down (a deadline, a land, a shutdown)
// ends in the same teardown as a remove, so the daemon takes the generated
// block out of the worktree there. Refs: HSWE-47.8.2
func TestBuildSandboxService_ATeardownTakesTheBlockOut(t *testing.T) {
	clock := func() time.Time { return time.Unix(0, 0).UTC() }
	hostRoot, worktree := t.TempDir(), t.TempDir()
	svc, _, closeAudit, err := buildSandboxService(nopManager{}, hostRoot, newPolicyStore(hostRoot, clock, testLogger()), clock)
	require.NoError(t, err)
	defer func() { _ = closeAudit() }()

	require.NoError(t, agentadapter.UpsertClaudeMd(worktree, agentadapter.SandboxEnv{WorktreePath: worktree}))
	_, err = svc.Register(context.Background(), model.SandboxLaunchOptions{
		TaskID: "MGIT-1", WorktreePath: worktree,
		ImageRef: "img@sha256:" + repeat64('a'),
		Network:  model.NetworkPolicy{Mode: model.NetworkModeNone},
	})
	require.NoError(t, err)

	require.NoError(t, svc.Remove(context.Background(), "MGIT-1", true))

	left, err := agentadapter.SandboxBlockFiles(worktree)
	require.NoError(t, err)
	assert.Empty(t, left, "a file still says the shell is routed into a sandbox")
}
