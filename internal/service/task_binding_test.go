package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
)

func TestWrites_InTaskBoundRepository_KeepTheBinding(t *testing.T) {
	ctx := context.Background()
	env := setupTestEnv(t)
	_, err := env.commit.CreateCommit(ctx, CreateCommitRequest{TaskID: "MGIT-9.1", AllowEmpty: true})
	require.NoError(t, err)
	require.NoError(t, gitstore.WriteBoundTaskInStore(env.repo.MgitDir(), "MGIT-9.2"))

	_, err = env.commit.CreateCommit(ctx, CreateCommitRequest{TaskID: "MGIT-9.3", AllowEmpty: true})
	assert.ErrorIs(t, err, model.ErrTaskMismatch)
	_, err = env.rollbk.RollbackTask(ctx, RollbackRequest{TaskID: "MGIT-9.1"})
	assert.ErrorIs(t, err, model.ErrTaskMismatch)
	_, err = env.rollbk.PreviewRollback(ctx, RollbackRequest{TaskID: "MGIT-9.1"})
	assert.ErrorIs(t, err, model.ErrTaskMismatch)

	for _, dryRun := range []bool{true, false} {
		_, err = env.squash.SquashTask(ctx, SquashRequest{TaskID: "MGIT-9.1", DryRun: dryRun})
		assert.ErrorIs(t, err, model.ErrTaskMismatch, "dry_run=%v", dryRun)
	}

	mine, err := env.commit.CreateCommit(ctx, CreateCommitRequest{AllowEmpty: true})
	require.NoError(t, err)
	assert.Equal(t, "MGIT-9.2", mine.TaskID.String())
}

func TestWrites_UnreadableTaskBinding_Refused(t *testing.T) {
	ctx := context.Background()
	env := setupTestEnv(t)
	require.NoError(t, os.Mkdir(filepath.Join(env.repo.MgitDir(), "bound-task"), 0o750))

	_, err := env.commit.CreateCommit(ctx, CreateCommitRequest{TaskID: "MGIT-9.1", AllowEmpty: true})
	assert.ErrorContains(t, err, "read task binding")
	_, err = env.rollbk.RollbackTask(ctx, RollbackRequest{TaskID: "MGIT-9.1"})
	assert.ErrorContains(t, err, "read task binding")
}
