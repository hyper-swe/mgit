package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/sandboxd/worktreesync"
	"github.com/hyper-swe/mgit/internal/store/index"
)

type recordResolver struct {
	projectionResolver
	state string
}

func (r recordResolver) WithSyncRecord(_ context.Context, _ string, publish func(string) error) error {
	return publish(r.state)
}

func TestLandingAdvancesGuestVersion(t *testing.T) {
	for _, action := range []string{"host", "guest", "both", "no record"} {
		t.Run(action, func(t *testing.T) {
			ctx := context.Background()
			f := newProjectionFixture(t)
			const task = "MGIT-317"
			require.NoError(t, f.idx.AddCommitToTask(ctx, task, f.base, "host-base", "test", 0))
			require.NoError(t, f.idx.AppendTaskCommit(ctx, index.TaskCommitInsert{TaskID: task, CommitHash: f.tip, ContentHash: "verified", Position: 1, Origin: index.OriginLand}))
			state, guest, store := t.TempDir(), t.TempDir(), t.TempDir()
			put := func(dir, name, data string) {
				t.Helper()
				require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(data), 0600))
			}
			put(store, "HEAD", "ref: refs/heads/task")
			put(guest, "existing.txt", "base\n")
			if action != "no record" {
				require.NoError(t, worktreesync.RecordDelivery(guest, state))
			}
			f.p.resolver = recordResolver{projectionResolver{f.native}, state}
			put(guest, "existing.txt", "guest\n")
			put(guest, "new.txt", "new\n")
			put(f.native, "unrelated.txt", "pending")
			if action == "guest" || action == "both" {
				put(guest, "existing.txt", "draft")
			}
			require.NoError(t, f.p.FastForward(ctx, task, f.tip))
			if action == "no record" {
				require.NoFileExists(t, filepath.Join(state, "sync-manifest.json"))
				require.NoError(t, f.p.Check(ctx, task))
				return
			}
			common, err := worktreesync.LoadManifest(state)
			require.NoError(t, err)
			require.NotContains(t, common, "unrelated.txt")
			require.Contains(t, common, "new.txt")
			if action != "guest" {
				put(f.native, "existing.txt", "host edit")
				put(f.native, "new.txt", "changed")
			}
			_, err = worktreesync.Sync(worktreesync.Request{WorktreePath: f.native, PrivateStorePath: store, GuestTree: guest, StateDir: state})
			if action == "both" {
				require.ErrorIs(t, err, worktreesync.ErrConflict)
				require.ErrorContains(t, err, "existing.txt")
				require.NoFileExists(t, filepath.Join(guest, "unrelated.txt"))
			} else {
				require.NoError(t, err)
				require.FileExists(t, filepath.Join(guest, "unrelated.txt"))
			}
			data, err := os.ReadFile(filepath.Join(guest, "existing.txt"))
			require.NoError(t, err)
			if action == "host" {
				require.Equal(t, "host edit", string(data))
			} else {
				require.Equal(t, "draft", string(data))
			}
		})
	}
}
