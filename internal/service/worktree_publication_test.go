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
