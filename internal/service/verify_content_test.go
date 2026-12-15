package service

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/sandboxd/land"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
)

type noopBrancher struct{}

func (noopBrancher) FastForward(context.Context, string, string) error { return nil }

func requireAllVerified(t *testing.T, env *testEnv, taskID string, rows int) {
	t.Helper()
	ctx := context.Background()
	report, err := NewVerifyService(env.cs, env.idx).VerifyContent(ctx, taskID)
	require.NoError(t, err)
	assert.Empty(t, report.Failures)
	assert.Empty(t, report.NotChecked)
	assert.Equal(t, rows, report.Verified)
}

// Every path that writes a ledger row stores what verify needs: each row
// recomputes from its git object and stored diffs. Refs: ADR-002, MGIT-11.12.8
func TestVerifyContent_EveryWritePathRecomputesClean(t *testing.T) {
	ctx := context.Background()

	t.Run("commit squash rollback", func(t *testing.T) {
		env := setupTestEnv(t)
		stageAndCommitFiles(t, env, "MGIT-50.1", "one", map[string]string{"f.txt": "one\n"})
		_, err := env.squash.SquashTask(ctx, SquashRequest{TaskID: "MGIT-50.1"})
		require.NoError(t, err)
		requireAllVerified(t, env, "MGIT-50.1", 2)

		// Bytes that are not UTF-8 reach the rollback hunks.
		stageAndCommitFiles(t, env, "MGIT-50.2", "two", map[string]string{"g.txt": "caf\xe9\n"})
		_, err = env.rollbk.RollbackTask(ctx, RollbackRequest{TaskID: "MGIT-50.2"})
		require.NoError(t, err)
		requireAllVerified(t, env, "MGIT-50.2", 2)
	})

	t.Run("cherry-pick", func(t *testing.T) {
		env := setupTestEnv(t)
		pick := stageAndCommitFiles(t, env, "MGIT-51.1", "add util", map[string]string{"util.txt": "u\n"})
		removeAndCommit(t, env, "MGIT-51.2", "drop util", "util.txt")
		_, err := env.commit.CherryPick(ctx, CherryPickRequest{SourceHash: pick.CommitID})
		require.NoError(t, err)
		requireAllVerified(t, env, "", 3)
	})

	t.Run("apply recovery", func(t *testing.T) {
		env := setupTestEnv(t)
		stageAndCommitFiles(t, env, "MGIT-52.1", "good", map[string]string{"f.txt": "good\n"})
		bad := stageAndCommitFiles(t, env, "MGIT-52.2", "bad", map[string]string{"f.txt": "bad\n"})
		inverse, err := gitstore.NewDiffStore(env.repo).DiffCommits(ctx, bad.CommitID, bad.ParentID)
		require.NoError(t, err)
		taskID, err := model.ParseTaskID("MGIT-52.2")
		require.NoError(t, err)
		revert := &model.Commit{TaskID: taskID, Message: "[MGIT:MGIT-52.2] Revert: crash", AgentID: "mgit-rollback"}
		hash, err := env.cs.CreateCommitFromDiffs(ctx, revert, inverse)
		require.NoError(t, err)
		require.NoError(t, env.repo.WriteApplyJournal(gitstore.ApplyJournal{
			Root: env.repo.Root(), CommitHash: hash,
			ContentHash: revert.ContentHash, ContentHashVersion: revert.ContentHashVersion,
			Index:       gitstore.ApplyIndexEntry{TaskID: "MGIT-52.2", AgentID: "mgit-rollback"},
			Diffs:       inverse,
			HashedDiffs: revert.HashedFileDiffs(),
		}))
		require.NoError(t, RecoverPendingApply(ctx, env.repo, env.cs, env.idx))
		requireAllVerified(t, env, "MGIT-52.2", 2)
	})

	t.Run("sandbox land", func(t *testing.T) {
		env := setupTestEnv(t)
		b := newPoolBuilder(t)
		pool, hash := singleCommitPool(b, "feat: land", "a.txt", "hello")
		require.NotEqual(t, plumbing.ZeroHash, hash)
		taskID, err := model.ParseTaskID("MGIT-53")
		require.NoError(t, err)
		commit, err := land.DeriveLandedCommit(b.raw(hash), pool, taskID, nil)
		require.NoError(t, err)

		lander := land.NewLander(land.NewStoreImporter(env.repo), env.idx, noopBrancher{})
		require.NoError(t, lander.Land(ctx, "MGIT-53", pool, []land.LandedCommit{{Commit: commit}}))

		requireAllVerified(t, env, "MGIT-53", 1)
	})
}

// A new insert site that forgets the diffs would write rows verify cannot
// recompute. Bundle import is the one site that has none. Refs: MGIT-11.12.8
func TestTaskCommitInsert_EverySiteStoresTheHashedDiffs(t *testing.T) {
	sites := 0
	for _, root := range []string{"..", "../../cmd"} {
		require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") ||
				strings.Contains(path, filepath.Join("store", "index")) || filepath.Base(path) == "bundle.go" {
				return err
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				lit, ok := n.(*ast.CompositeLit)
				if !ok {
					return true
				}
				sel, ok := lit.Type.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "TaskCommitInsert" {
					return true
				}
				sites++
				keys := map[string]bool{}
				for _, e := range lit.Elts {
					if kv, ok := e.(*ast.KeyValueExpr); ok {
						if id, ok := kv.Key.(*ast.Ident); ok {
							keys[id.Name] = true
						}
					}
				}
				assert.True(t, keys["HashedDiffs"], "%s: TaskCommitInsert without HashedDiffs", path)
				return true
			})
			return nil
		}))
	}
	assert.GreaterOrEqual(t, sites, 6)
}
