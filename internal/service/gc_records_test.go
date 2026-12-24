package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gitstore "github.com/hyper-swe/mgit/internal/store/git"
	"github.com/hyper-swe/mgit/internal/store/index"
)

const gcTask = "MGIT-11.3"

// emptyTreeID is git's id of the tree without entries, which init writes.
const emptyTreeID = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// strayCommit writes and records a commit that no branch leads to.
func strayCommit(t *testing.T, env *testEnv, tree, parent, message string) string {
	t.Helper()
	raw := "tree " + tree + "\n"
	if parent != "" {
		raw += "parent " + parent + "\n"
	}
	raw += fmt.Sprintf("author a <a@mgit> 1700000000 +0000\ncommitter a <a@mgit> 1700000000 +0000\n\n%s\n", message)
	id, err := env.repo.WriteRawObject(plumbing.CommitObject, []byte(raw))
	require.NoError(t, err)
	recordCommit(t, env, id)
	return id
}

func recordCommit(t *testing.T, env *testEnv, id string) {
	t.Helper()
	require.NoError(t, env.idx.AppendTaskCommit(context.Background(), index.TaskCommitInsert{
		TaskID: gcTask, CommitHash: id, AgentID: "a", Origin: index.OriginHost,
	}))
}

func packCount(t *testing.T, env *testEnv) int {
	t.Helper()
	packs, err := filepath.Glob(filepath.Join(env.repo.MgitDir(), "objects", "pack", "*.pack"))
	require.NoError(t, err)
	return len(packs)
}

// One ref keeps a whole line of commits, and a second run writes no more.
func TestGCService_Run_KeepsRecordedCommitsWithOneRefForALine(t *testing.T) {
	env, gcSvc := setupGCEnv(t)
	ctx := context.Background()
	first := strayCommit(t, env, emptyTreeID, "", "first")
	second := strayCommit(t, env, emptyTreeID, first, "second")

	result, err := gcSvc.Run(ctx, GCRequest{Aggressive: true})
	require.NoError(t, err)
	assert.Equal(t, 1, result.KeptRefs)
	assert.Zero(t, result.Incomplete)

	result, err = gcSvc.Run(ctx, GCRequest{Aggressive: true})
	require.NoError(t, err)
	assert.Zero(t, result.KeptRefs)
	commits := gitstore.NewCommitStore(env.repo)
	for _, id := range []string{first, second} {
		_, err := commits.GetCommit(ctx, id)
		assert.NoError(t, err, id)
	}
}

// A recorded commit without its whole history gets no ref, which would make
// every later gc fail. gc says so, and keeps the old pack that holds a part of
// it. A pack whose objects are all in the new one goes, so the store does not
// grow with every gc.
func TestGCService_Run_IncompleteRecordedCommit_KeepsThePackItNeeds(t *testing.T) {
	env, gcSvc := setupGCEnv(t)
	ctx := context.Background()
	raw := func(kind plumbing.ObjectType, content string) string {
		id, err := env.repo.WriteRawObject(kind, []byte(content))
		require.NoError(t, err)
		return id
	}
	blob := plumbing.NewHash(raw(plumbing.BlobObject, "only here\n"))
	tree := raw(plumbing.TreeObject, "100644 only.txt\x00"+string(blob[:]))
	whole := raw(plumbing.CommitObject, "tree "+tree+
		"\nauthor a <a@mgit> 1700000000 +0000\ncommitter a <a@mgit> 1700000000 +0000\n\nnot recorded\n")
	ref := filepath.Join(env.repo.MgitDir(), "refs", "heads", "for-one-gc")
	require.NoError(t, os.WriteFile(ref, []byte(whole+"\n"), 0o600))
	_, err := gcSvc.Run(ctx, GCRequest{Aggressive: true})
	require.NoError(t, err)
	require.NoError(t, os.Remove(ref))
	require.Equal(t, 1, packCount(t, env))
	gone := "1111111111111111111111111111111111111111"
	needs := strayCommit(t, env, tree, gone, "its parent is gone")
	strayCommit(t, env, gone, "", "its tree is gone")

	for run := range 3 {
		_, err = env.commit.CreateCommit(ctx, CreateCommitRequest{AllowEmpty: true, TaskID: gcTask, AgentID: "a", Message: fmt.Sprintf("new %d", run)})
		require.NoError(t, err)
		result, err := gcSvc.Run(ctx, GCRequest{Aggressive: true})
		require.NoError(t, err, "run %d", run)
		assert.Equal(t, 2, result.Incomplete, "run %d", run)
		assert.Zero(t, result.KeptRefs, "run %d", run)
		assert.Equal(t, 2, packCount(t, env), "run %d: the pack that is needed and the new one", run)
		_, err = gitstore.NewCommitStore(env.repo).GetFileFromCommit(ctx, needs, "only.txt")
		assert.NoError(t, err, "run %d", run)
	}
}

// A record whose commit never was in this store, as after a bundle import,
// holds nothing up.
func TestGCService_Run_RecordWithoutItsCommit_IsPassedOver(t *testing.T) {
	env, gcSvc := setupGCEnv(t)
	recordCommit(t, env, "2222222222222222222222222222222222222222")

	result, err := gcSvc.Run(context.Background(), GCRequest{Aggressive: true})

	require.NoError(t, err)
	assert.Equal(t, "packed", result.Status)
	assert.Zero(t, result.KeptRefs)
	assert.Zero(t, result.Incomplete)
}
