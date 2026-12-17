package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/sandboxd/worktreesync"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
	"github.com/hyper-swe/mgit/internal/store/index"
)

// A pending guest commit is an ancestor, not proof that a later sync
// never delivered a newer version. Run alongside the unsynced-tip case.
func TestLandingRetryKeepsNewerSync(t *testing.T) {
	checkRetryAfterSync(t, false)
}

// The native tip is not necessarily the version last delivered to the guest.
func TestLandingRetryKeepsIntermediateSync(t *testing.T) {
	checkRetryAfterSync(t, true)
}

func checkRetryAfterSync(t *testing.T, commitBeforeRetry bool) {
	f := newProjectionFixture(t)
	ctx := context.Background()
	const task = "MGIT-317"
	state, guest, store := t.TempDir(), t.TempDir(), t.TempDir()
	f.p.resolver = recordResolver{projectionResolver{f.native}, state}
	require.NoError(t, f.idx.AddCommitToTask(ctx, task, f.base, "host-base", "test", 0))
	require.NoError(t, f.idx.AppendTaskCommit(ctx, index.TaskCommitInsert{
		TaskID: task, CommitHash: f.tip, ContentHash: "verified", SandboxID: "sandbox",
		Position: 1, Origin: index.OriginLand,
	}))
	put := func(dir, name, body string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0600))
	}
	put(store, "HEAD", "ref: refs/heads/task")
	put(guest, "existing.txt", "guest\n")
	put(guest, "new.txt", "new\n")
	put(state, "sync-manifest.json", "{")
	require.ErrorContains(t, f.p.FastForward(ctx, task, f.tip), "record landed changes")
	// Recover the missing baseline; the first sync recognizes equal copies.
	require.NoError(t, worktreesync.SaveManifest(state, worktreesync.Manifest{}))
	req := worktreesync.Request{WorktreePath: f.native, GuestTree: guest, StateDir: state, PrivateStorePath: store}
	_, err := worktreesync.Sync(req)
	require.NoError(t, err)
	repo, err := f.p.target(ctx, task)
	require.NoError(t, err)
	defer func() { _ = repo.Close() }()
	put(f.native, "new.txt", "native v2")
	require.NoError(t, gitstore.NewWorktreeStore(repo).Add(ctx, "new.txt"))
	_, err = gitstore.NewCommitStore(repo).CreateCommit(ctx, &model.Commit{AgentID: "test", Message: "test: native change"})
	require.NoError(t, err)
	result, err := worktreesync.Sync(req)
	require.NoError(t, err)
	require.Contains(t, result.Updated, "new.txt")
	before, err := worktreesync.LoadManifest(state)
	require.NoError(t, err)
	require.Contains(t, before, "new.txt")
	if commitBeforeRetry {
		put(f.native, "new.txt", "native v3")
		require.NoError(t, gitstore.NewWorktreeStore(repo).Add(ctx, "new.txt"))
		_, err = gitstore.NewCommitStore(repo).CreateCommit(ctx, &model.Commit{AgentID: "test", Message: "test: native change after sync"})
		require.NoError(t, err)
	}
	require.NoError(t, f.p.Check(ctx, task))
	after, err := worktreesync.LoadManifest(state)
	require.NoError(t, err)
	require.Equal(t, before["new.txt"], after["new.txt"], "retry rewound the common version")
	if !commitBeforeRetry {
		put(f.native, "new.txt", "native v3")
	}
	result, err = worktreesync.Sync(req)
	require.NoError(t, err)
	require.Contains(t, result.Updated, "new.txt")
	data, err := os.ReadFile(filepath.Join(guest, "new.txt"))
	require.NoError(t, err)
	require.Equal(t, "native v3", string(data))
}
