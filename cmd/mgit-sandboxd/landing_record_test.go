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

func landingDoc(value string) string {
	return "# Notes\n\n<!-- BEGIN mgit-sandbox (generated; do not edit) -->\n" + value + "\n<!-- END mgit-sandbox -->\n"
}

func TestLandingAdvancesGuestVersion(t *testing.T) {
	for _, action := range []string{"host", "guest", "both", "no record", "no seam", "generated", "deleted"} {
		t.Run(action, func(t *testing.T) {
			ctx := context.Background()
			f := newProjectionFixtureMode(t, action)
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
			if action == "generated" {
				put(guest, "AGENTS.md", landingDoc("base"))
			}
			if action != "no record" && action != "no seam" {
				require.NoError(t, worktreesync.RecordDelivery(guest, state))
			}
			if action != "no seam" {
				f.p.resolver = recordResolver{projectionResolver{f.native}, state}
			}
			put(guest, "existing.txt", "guest\n")
			put(guest, "new.txt", "new\n")
			if action == "generated" {
				put(guest, "AGENTS.md", landingDoc("commit"))
			}
			if action == "deleted" {
				require.NoError(t, os.Remove(filepath.Join(guest, "existing.txt")))
			}
			committed, err := worktreesync.BuildManifest(guest)
			require.NoError(t, err)
			put(f.native, "unrelated.txt", "pending")
			if action == "guest" || action == "both" {
				put(guest, "existing.txt", "draft")
			}
			require.NoError(t, f.p.FastForward(ctx, task, f.tip))
			if action == "no record" || action == "no seam" {
				rows, err := f.idx.GetContentSnapshot(ctx, task)
				require.NoError(t, err)
				require.Len(t, rows, 2)
				require.Equal(t, f.tip, rows[1].CommitHash)
				require.Equal(t, index.AdmissionDelivered, rows[1].State)
				require.NoFileExists(t, filepath.Join(state, "sync-manifest.json"))
				require.NoError(t, f.p.Check(ctx, task))
				return
			}
			common, err := worktreesync.LoadManifest(state)
			require.NoError(t, err)
			require.NotContains(t, common, "unrelated.txt")

			req := worktreesync.Request{WorktreePath: f.native, PrivateStorePath: store, GuestTree: guest, StateDir: state}
			switch action {
			case "generated":
				require.Contains(t, committed, "AGENTS.md")
				require.Equal(t, committed["AGENTS.md"].Hash, common["AGENTS.md"].Hash)
				result, err := worktreesync.Sync(req)
				require.NoError(t, err)
				require.Contains(t, result.Updated, "AGENTS.md")
				data, err := os.ReadFile(filepath.Join(guest, "AGENTS.md"))
				require.NoError(t, err)
				require.Equal(t, landingDoc("host"), string(data))
				return
			case "deleted":
				require.NoFileExists(t, filepath.Join(f.native, "existing.txt"))
				require.NotContains(t, common, "existing.txt")
				put(guest, "existing.txt", "base\n")
				_, err := worktreesync.Sync(req)
				require.NoError(t, err)
				data, err := os.ReadFile(filepath.Join(guest, "existing.txt"))
				require.NoError(t, err)
				require.Equal(t, "base\n", string(data))
				return
			}
			require.Contains(t, common, "new.txt")
			if action != "guest" {
				put(f.native, "existing.txt", "host edit")
				put(f.native, "new.txt", "changed")
			}
			_, err = worktreesync.Sync(req)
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
