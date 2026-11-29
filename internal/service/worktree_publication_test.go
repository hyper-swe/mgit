package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	gogit "github.com/go-git/go-git/v5"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
	"github.com/hyper-swe/mgit/internal/store/publish"
)

func newPublicationFixture(t *testing.T) (*WorktreeService, *testEnv, string) {
	t.Helper()
	env, dir := envOverRealGit(t)
	repo, err := gogit.PlainOpen(dir)
	require.NoError(t, err)
	head, err := repo.Head()
	require.NoError(t, err)
	sync := NewSyncService(env.repo, env.wt, env.cs, "", fixedClock())
	return NewWorktreeService(env.idx, env.branch, env.wt, fixedClock()).WithSync(sync, env.repo, env.cs), env, head.Hash().String()
}

func TestExactReservationBeforePublish(t *testing.T) {
	for _, kind := range []string{"restart", "empty_destination", "independent_store"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			svc, env, oid := newPublicationFixture(t)
			parent, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			dest := filepath.Join(parent, "task")
			opts := model.WorktreeAddOptions{Path: dest, TaskID: "reserve-A"}
			var competing os.FileInfo
			stop := errors.New("fixture interrupted after reservation")
			svc.publishDirectory = func(stage, path string) error {
				pending, err := env.idx.PendingWorktree(ctx, path, opts.TaskID, model.TaskBranchName(opts.TaskID))
				require.NoError(t, err)
				require.NotNil(t, pending)
				require.Equal(t, stage, pending.Stage)
				if kind == "restart" {
					return stop
				}
				if kind == "empty_destination" {
					require.NoError(t, os.Mkdir(path, 0700))
				} else {
					winner, wenv, wid := newPublicationFixture(t)
					w, err := winner.AddExact(ctx, model.WorktreeAddOptions{Path: path, TaskID: "reserve-B"}, wid)
					require.NoError(t, err)
					held, err := wenv.idx.GetWorktree(ctx, path)
					require.NoError(t, err)
					require.Equal(t, w.TaskID, held.TaskID)
				}
				competing, err = os.Stat(path)
				require.NoError(t, err)
				return publish.Directory(stage, path)
			}
			receipt, err := svc.AddExact(ctx, opts, oid)
			require.Error(t, err)
			require.Nil(t, receipt)
			if kind == "restart" {
				require.ErrorIs(t, err, stop)
				require.NoDirExists(t, dest)
				svc.publishDirectory = publish.Directory
				recovered, err := svc.AddExact(ctx, opts, oid)
				require.NoError(t, err)
				require.Equal(t, oid, recovered.SourceGitCommit)
			} else {
				after, err := os.Stat(dest)
				require.NoError(t, err)
				require.True(t, os.SameFile(competing, after))
				if kind == "empty_destination" {
					entries, err := os.ReadDir(dest)
					require.NoError(t, err)
					require.Empty(t, entries)
				}
				_, err = env.idx.GetWorktree(ctx, dest)
				require.ErrorIs(t, err, model.ErrWorktreeNotFound)
				_, err = env.branch.GetBranch(ctx, model.TaskBranchName(opts.TaskID))
				require.ErrorIs(t, err, model.ErrBranchNotFound)
			}
			pending, err := env.idx.PendingWorktree(ctx, dest, opts.TaskID, model.TaskBranchName(opts.TaskID))
			require.NoError(t, err)
			require.Nil(t, pending)
		})
	}
}

// Each case changes exactly one ownership invariant after reservation. The
// other invariants still match, so a different guard cannot mask its removal.
func TestExactRecoveryRefusesChangedOwnership(t *testing.T) {
	for _, kind := range []string{"identity", "request", "manifest", "branch"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			svc, env, oid := newPublicationFixture(t)
			parent, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			opts := model.WorktreeAddOptions{Path: filepath.Join(parent, "work"), TaskID: "recover-A"}
			branch := model.TaskBranchName(opts.TaskID)
			stop := errors.New("interrupt")
			svc.publishDirectory = func(stage, dest string) error {
				if err := publish.Directory(stage, dest); err != nil {
					return err
				}
				return stop // published, but no ref or active binding yet
			}
			_, err = svc.AddExact(ctx, opts, oid)
			require.ErrorIs(t, err, stop)
			pending, err := env.idx.PendingWorktree(ctx, opts.Path, opts.TaskID, branch)
			require.NoError(t, err)
			require.NotNil(t, pending)
			svc.publishDirectory = publish.Directory
			retry := opts
			var reason, moved string
			switch kind {
			case "identity":
				saved := filepath.Join(parent, "original")
				require.NoError(t, os.Rename(opts.Path, saved))
				require.NoError(t, os.Mkdir(opts.Path, 0700))
				entries, err := os.ReadDir(saved)
				require.NoError(t, err)
				for _, entry := range entries {
					require.NoError(t, os.Rename(filepath.Join(saved, entry.Name()), filepath.Join(opts.Path, entry.Name())))
				}
				digest, err := publicationManifest(opts.Path)
				require.NoError(t, err)
				require.Equal(t, pending.Manifest, digest)
				id, err := publish.Identity(opts.Path)
				require.NoError(t, err)
				require.NotEqual(t, pending.Identity, id)
				reason = "directory identity changed"
			case "request":
				retry.TaskID = "recover-B"
				reason = "recovery required for reservation"
			case "manifest":
				require.NoError(t, os.WriteFile(filepath.Join(opts.Path, "main.go"), []byte("my edit"), 0600))
				reason = "publication changed"
			case "branch":
				moved, err = env.cs.CreateDetachedCommit(&model.Commit{AgentID: model.SyncAgentID, Message: "other work"}, pending.Base, []gitstore.SnapshotFile{{Path: "other", Mode: 0100644, Content: []byte("other")}})
				require.NoError(t, err)
				require.NotEqual(t, pending.Base, moved)
				_, err = env.branch.CreateBranchAt(ctx, opts.TaskID, moved)
				require.NoError(t, err)
				reason = "branch " + branch + " moved"
			}
			before, err := publicationManifest(opts.Path)
			require.NoError(t, err)
			receipt, err := svc.AddExact(ctx, retry, oid)
			require.ErrorContains(t, err, reason)
			require.Nil(t, receipt)
			after, err := publicationManifest(opts.Path)
			require.NoError(t, err)
			require.Equal(t, before, after)
			still, err := env.idx.PendingWorktree(ctx, opts.Path, opts.TaskID, branch)
			require.NoError(t, err)
			require.Equal(t, pending, still)
			_, err = env.idx.GetWorktree(ctx, opts.Path)
			require.ErrorIs(t, err, model.ErrWorktreeNotFound)
			if moved != "" {
				br, err := env.branch.GetBranch(ctx, branch)
				require.NoError(t, err)
				require.Equal(t, moved, br.HeadCommit)
			}
		})
	}
}
