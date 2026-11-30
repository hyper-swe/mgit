package git

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/hyper-swe/mgit/internal/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const unreadableDir = `directory "dir" cannot be read`

// unreadableDirRepo is a repository whose branch tip holds kept.txt and
// zeta.txt, plus a child commit that lists the same two files after a
// directory the store does not hold.
type unreadableDirRepo struct {
	repo        *Repository
	branch      plumbing.ReferenceName
	good        plumbing.Hash
	goodTree    plumbing.Hash
	damaged     plumbing.Hash
	damagedTree plumbing.Hash
}

// storeChildCommit stores a commit with one parent.
func storeChildCommit(t *testing.T, repo *Repository, message string, tree, parent plumbing.Hash) plumbing.Hash {
	t.Helper()
	sig := object.Signature{Name: "dev", Email: "dev@x", When: fixedClock()()}
	obj := repo.repo.Storer.NewEncodedObject()
	require.NoError(t, (&object.Commit{
		Author: sig, Committer: sig, Message: message,
		TreeHash: tree, ParentHashes: []plumbing.Hash{parent},
	}).Encode(obj))
	hash, err := repo.repo.Storer.SetEncodedObject(obj)
	require.NoError(t, err)
	return hash
}

func newUnreadableDirRepo(t *testing.T) unreadableDirRepo {
	t.Helper()
	repo := initTestRepo(t)
	content, err := writeBlob(repo.repo.Storer, []byte("keep me\n"))
	require.NoError(t, err)
	file := func(name string) object.TreeEntry {
		return object.TreeEntry{Name: name, Mode: filemode.Regular, Hash: content}
	}
	goodTree, err := writeFlatTree(repo.repo.Storer, []object.TreeEntry{file("kept.txt"), file("zeta.txt")})
	require.NoError(t, err)
	damagedTree, err := writeFlatTree(repo.repo.Storer, []object.TreeEntry{
		{Name: "dir", Mode: filemode.Dir, Hash: plumbing.NewHash(absentHash)},
		file("kept.txt"), file("zeta.txt"),
	})
	require.NoError(t, err)
	head, err := repo.Head()
	require.NoError(t, err)
	good := storeChildCommit(t, repo, "both files", goodTree, plumbing.NewHash(head))
	damaged := storeChildCommit(t, repo, "a directory is absent", damagedTree, good)
	branch := pointHeadAt(t, repo, good)
	for _, name := range []string{"kept.txt", "zeta.txt"} {
		require.NoError(t, os.WriteFile(filepath.Join(repo.Root(), name), []byte("keep me\n"), 0o600))
	}
	ref := plumbing.NewHashReference(plumbing.NewBranchReferenceName("damaged"), damaged)
	require.NoError(t, repo.repo.Storer.SetReference(ref))
	return unreadableDirRepo{repo, branch, good, goodTree, damaged, damagedTree}
}

func (r unreadableDirRepo) assertFilesKept(t *testing.T) {
	t.Helper()
	for _, name := range []string{"kept.txt", "zeta.txt"} {
		got, err := os.ReadFile(filepath.Join(r.repo.Root(), name)) //nolint:gosec // test path
		if assert.NoError(t, err, name) {
			assert.Equal(t, "keep me\n", string(got))
		}
	}
}

func (r unreadableDirRepo) tip(t *testing.T) plumbing.Hash {
	t.Helper()
	ref, err := r.repo.repo.Storer.Reference(r.branch)
	require.NoError(t, err)
	return ref.Hash()
}

// A directory that cannot be read must stop the operation: a shorter file list
// would delete or drop every file listed after it.
// Refs: HSWE-49
func TestUnreadableDirectory_ChangingOperationsFailAndChangeNothing(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		run  func(r unreadableDirRepo) error
	}{
		{"checkout", func(r unreadableDirRepo) error {
			return NewWorktreeStore(r.repo).Checkout(ctx, "damaged")
		}},
		{"fast-forward", func(r unreadableDirRepo) error {
			return NewMergeStore(r.repo).FastForward(ctx, r.branch.Short(), r.damaged.String())
		}},
		{"delivered fast-forward", func(r unreadableDirRepo) error {
			return NewMergeStore(r.repo).FastForwardDelivered(ctx, r.branch.Short(), r.damaged.String())
		}},
		{"merge", func(r unreadableDirRepo) error {
			_, err := NewMergeStore(r.repo).CreateMergeCommit(ctx, "merge", r.damaged.String())
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newUnreadableDirRepo(t)
			assert.ErrorContains(t, tc.run(r), unreadableDir)
			assert.Equal(t, r.good, r.tip(t), "branch moved")
			r.assertFilesKept(t)
		})
	}
}

// Committing on a tip with an unreadable directory must not record a commit
// that has lost the files listed after it.
// Refs: HSWE-49
func TestUnreadableDirectory_CommitIsRefused(t *testing.T) {
	ctx := context.Background()
	r := newUnreadableDirRepo(t)
	pointHeadAt(t, r.repo, r.damaged)
	require.NoError(t, os.WriteFile(filepath.Join(r.repo.Root(), "new.txt"), []byte("new\n"), 0o600))
	task, err := model.ParseTaskID("MGIT-1")
	require.NoError(t, err)

	err = NewWorktreeStore(r.repo).Add(ctx, "new.txt")
	if err == nil {
		_, err = NewCommitStore(r.repo).CreateCommit(ctx, &model.Commit{TaskID: task, Message: "add", AgentID: "agent"})
	}

	assert.ErrorContains(t, err, unreadableDir)
	assert.Equal(t, r.damaged, r.tip(t), "a commit was made")
}

// Every reader of a recorded tree reports an unreadable directory instead of
// answering from part of the tree.
// Refs: HSWE-49
func TestUnreadableDirectory_ReadersReportIt(t *testing.T) {
	ctx := context.Background()
	r := newUnreadableDirRepo(t)
	diffs := NewDiffStore(r.repo)
	good, damaged := r.good.String(), r.damaged.String()
	snapshotRef := plumbing.ReferenceName(snapshotRefPrefix + "MGIT-1/damaged-snapshot")
	require.NoError(t, r.repo.repo.Storer.SetReference(plumbing.NewHashReference(snapshotRef, r.damaged)))
	restored := filepath.Join(t.TempDir(), "restored")
	materialized := filepath.Join(t.TempDir(), "materialized")

	cases := []struct {
		name string
		run  func() error
	}{
		{"diff commits", func() error { _, err := diffs.DiffCommits(ctx, good, damaged); return err }},
		{"diff statistics", func() error { _, err := diffs.DiffStats(ctx, good, damaged); return err }},
		{"patch", func() error { _, err := diffs.PatchBetween(ctx, good, damaged); return err }},
		{"patch to a tree", func() error {
			_, err := diffs.PatchFromCommitToTree(ctx, good, r.damagedTree.String())
			return err
		}},
		{"diff trees", func() error {
			_, err := diffs.DiffTrees(ctx, r.goodTree.String(), r.damagedTree.String())
			return err
		}},
		{"conflicting paths", func() error {
			_, err := NewMergeStore(r.repo).ConflictingPaths(ctx, good, damaged, good)
			return err
		}},
		// the scan reads three commits, and each one is pinned by its own case. Refs: MGIT-347
		{"conflicting paths, base side", func() error {
			_, err := NewMergeStore(r.repo).ConflictingPaths(ctx, damaged, good, good)
			return err
		}},
		{"conflicting paths, right side", func() error {
			_, err := NewMergeStore(r.repo).ConflictingPaths(ctx, good, good, damaged)
			return err
		}},
		{"list a tree", func() error {
			_, err := NewTreeStore(r.repo).TraverseTree(ctx, r.damagedTree.String())
			return err
		}},
		{"materialize a branch elsewhere", func() error {
			return NewWorktreeStore(r.repo).MaterializeBranchTo(ctx, "damaged", materialized)
		}},
		{"restore a snapshot", func() error {
			_, err := NewSnapshotStore(r.repo).Materialize(ctx, "damaged-snapshot", restored)
			return err
		}},
		{"squash", func() error {
			_, err := NewCommitStore(r.repo).BuildSquashTree(ctx, []string{damaged})
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.ErrorContains(t, tc.run(), unreadableDir)
		})
	}
	assert.NoDirExists(t, restored, "part of a snapshot was restored")
	assert.NoDirExists(t, materialized, "part of a branch was materialized")
}

// Listing a tree reports an entry it refuses instead of stopping early.
// Refs: HSWE-49
func TestTraverseTree_ReportsARefusedEntry(t *testing.T) {
	repo := initTestRepo(t)
	content, err := writeBlob(repo.repo.Storer, []byte("x\n"))
	require.NoError(t, err)
	tree, err := writeFlatTree(repo.repo.Storer, []object.TreeEntry{{Name: "..", Mode: filemode.Regular, Hash: content}})
	require.NoError(t, err)

	_, err = NewTreeStore(repo).TraverseTree(context.Background(), tree.String())

	assert.ErrorContains(t, err, `invalid path ".."`)
}
