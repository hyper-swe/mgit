package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/store/gitref"
	"github.com/hyper-swe/mgit/internal/store/lock"
)

// Reading git's committed tree, comparing the checkout with it and writing its
// blobs all grow with the size of the project. Done under the repo lock, a few
// concurrent `mgit work` calls queue behind each other's file work until a
// waiter gives up. That work moves no ref and registers nothing, so it must be
// finished before the lock is asked for. Here another holder has the lock: Add
// still reads the tree and writes its blob, then is refused, having claimed
// nothing. Refs: MGIT-120, MGIT-283, ADR-009
func TestWorktreeAdd_ForkBaseFileWork_DoesNotNeedTheRepoLock(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	dir := lockDir(t, env)

	content := []byte("package committed\n")
	reads := 0
	syncSvc := newSyncService(env, "head-A", "").
		withCommittedFilesReader(func(string) (gitref.CommittedSnapshot, error) {
			reads++
			return gitref.CommittedSnapshot{
				Head:  "0123456789abcdef",
				Files: []gitref.CommittedFile{{Path: "committed.go", Mode: 0o100644, Content: content}},
			}, nil
		})
	wtSvc := NewWorktreeService(env.idx, env.branch, env.wt, fixedClock()).
		WithSync(syncSvc, env.repo, env.cs).
		WithLocker(lock.NewGuarder(dir, 0))

	held, err := lock.Acquire(dir, 0)
	require.NoError(t, err)
	defer func() { require.NoError(t, held.Release()) }()

	path := filepath.Join(t.TempDir(), "wt-a")
	_, err = wtSvc.Add(ctx, model.WorktreeAddOptions{Path: path, TaskID: "MGIT-120.9"})
	require.ErrorIs(t, err, lock.ErrLockHeld, "the claim itself still needs the lock")

	assert.Equal(t, 1, reads, "git's committed tree is read without the lock")
	blob := plumbing.ComputeHash(plumbing.BlobObject, content).String()
	assert.FileExists(t, filepath.Join(dir, "objects", blob[:2], blob[2:]),
		"the committed file's blob is written without the lock")
	registered, err := wtSvc.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, registered, "nothing is claimed without the lock")
	_, err = env.branch.GetBranch(ctx, "task/MGIT-120.9")
	require.Error(t, err, "no task branch is created without the lock")
	_, err = os.Stat(path)
	assert.True(t, os.IsNotExist(err), "nothing is materialized without the lock")
}
