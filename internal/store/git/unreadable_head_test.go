package git

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// absentHash names an object the store does not hold.
const absentHash = "1111111111111111111111111111111111111111"

// pointHeadAt moves the checked-out branch to hash and returns its ref name.
func pointHeadAt(t *testing.T, repo *Repository, hash plumbing.Hash) plumbing.ReferenceName {
	t.Helper()
	head, err := repo.currentRef()
	require.NoError(t, err)
	require.NoError(t, repo.repo.Storer.SetReference(plumbing.NewHashReference(head.Name(), hash)))
	return head.Name()
}

// storeTreelessCommit stores a commit whose tree the store does not hold.
func storeTreelessCommit(t *testing.T, repo *Repository) plumbing.Hash {
	t.Helper()
	sig := object.Signature{Name: "dev", Email: "dev@x", When: fixedClock()()}
	obj := repo.repo.Storer.NewEncodedObject()
	require.NoError(t, (&object.Commit{
		Author: sig, Committer: sig, Message: "tree is absent",
		TreeHash: plumbing.NewHash(absentHash),
	}).Encode(obj))
	hash, err := repo.repo.Storer.SetEncodedObject(obj)
	require.NoError(t, err)
	return hash
}

// An operation that has to read the branch tip must say what it could not
// read, and must leave the branch, the staging area and the files alone.
// Refs: MGIT-9.2
func TestUnreadableHead_OperationsFailAndChangeNothing(t *testing.T) {
	ctx := context.Background()
	damage := []struct {
		name  string
		tip   func(*testing.T, *Repository) plumbing.Hash
		cause string
	}{
		{"commit absent", func(*testing.T, *Repository) plumbing.Hash { return plumbing.NewHash(absentHash) }, "object not found"},
		{"tree absent", storeTreelessCommit, "object not found"},
	}
	operations := []struct {
		name string
		want string
		run  func(*Repository) error
	}{
		{"dirty check", "dirty check: read HEAD tree", func(r *Repository) error {
			_, err := r.DirtyPaths([]string{"kept.txt"})
			return err
		}},
		{"build tree", "HEAD", func(r *Repository) error {
			_, err := NewTreeStore(r).BuildTree(ctx, nil)
			return err
		}},
		{"add missing path", "HEAD", func(r *Repository) error {
			return NewWorktreeStore(r).Add(ctx, "gone.txt")
		}},
		{"add all", "HEAD", func(r *Repository) error {
			return NewWorktreeStore(r).Add(ctx, ".")
		}},
		{"materialize branch", "materialize branch", func(r *Repository) error {
			head, err := r.currentRef()
			if err != nil {
				return err
			}
			return NewWorktreeStore(r).MaterializeBranchTo(ctx, head.Name().Short(), filepath.Join(r.Root(), "out"))
		}},
		{"nested repository scan", "nested-repo scan: load", func(r *Repository) error {
			_, err := NewWorktreeStore(r).RecordedNestedRepos(ctx)
			return err
		}},
		{"clean", "clean:", func(r *Repository) error {
			return NewWorktreeStore(r).Clean(ctx)
		}},
		{"staged tree comparison", "HEAD", func(r *Repository) error {
			_, err := NewCommitStore(r).StagedTreeMatchesHead()
			return err
		}},
	}

	for _, d := range damage {
		for _, op := range operations {
			t.Run(d.name+"/"+op.name, func(t *testing.T) {
				repo := initTestRepo(t)
				file := filepath.Join(repo.Root(), "kept.txt")
				require.NoError(t, os.WriteFile(file, []byte("keep me\n"), 0o600))
				tip := d.tip(t, repo)
				branch := pointHeadAt(t, repo, tip)
				staged, err := repo.StagedSnapshot()
				require.NoError(t, err)

				err = op.run(repo)

				require.Error(t, err)
				assert.ErrorContains(t, err, op.want)
				assert.ErrorContains(t, err, d.cause)
				ref, refErr := repo.repo.Storer.Reference(branch)
				require.NoError(t, refErr)
				assert.Equal(t, tip, ref.Hash(), "branch moved")
				after, stagedErr := repo.StagedSnapshot()
				require.NoError(t, stagedErr)
				assert.Equal(t, staged, after, "staging changed")
				got, readErr := os.ReadFile(file) //nolint:gosec // test path
				require.NoError(t, readErr)
				assert.Equal(t, "keep me\n", string(got))
				assert.NoDirExists(t, filepath.Join(repo.Root(), "out"))
			})
		}
	}
}

// Reading history by hash reports an absent commit or tree to the caller.
// Refs: MGIT-9.2
func TestUnreadableCommit_ReadsReportTheAbsentObject(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)
	good, err := repo.Head()
	require.NoError(t, err)
	treeless := storeTreelessCommit(t, repo).String()

	goodCommit, err := repo.repo.CommitObject(plumbing.NewHash(good))
	require.NoError(t, err)
	goodTree := goodCommit.TreeHash.String()

	reads := []struct {
		name string
		want string
		run  func() error
	}{
		{"parents of an unknown commit", model.ErrCommitNotFound.Error(), func() error {
			_, err := NewCommitStore(repo).Parents(ctx, absentHash)
			return err
		}},
		{"file from an unknown commit", model.ErrCommitNotFound.Error(), func() error {
			_, err := NewCommitStore(repo).GetFileFromCommit(ctx, absentHash, "a.txt")
			return err
		}},
		{"file from a treeless commit", "get tree for commit", func() error {
			_, err := NewCommitStore(repo).GetFileFromCommit(ctx, treeless, "a.txt")
			return err
		}},
		{"diff from a treeless commit", "get from tree", func() error {
			_, err := NewDiffStore(repo).DiffCommits(ctx, treeless, good)
			return err
		}},
		{"diff to a treeless commit", "get to tree", func() error {
			_, err := NewDiffStore(repo).DiffCommits(ctx, good, treeless)
			return err
		}},
		{"diff from an unknown tree", "read base tree", func() error {
			_, err := NewDiffStore(repo).DiffTrees(ctx, absentHash, absentHash)
			return err
		}},
		{"diff to an unknown tree", "read result tree", func() error {
			_, err := NewDiffStore(repo).DiffTrees(ctx, goodTree, absentHash)
			return err
		}},
		{"merge base with an unknown commit", absentHash, func() error {
			_, err := NewMergeStore(repo).MergeBase(ctx, good, absentHash)
			return err
		}},
		{"squash of an unknown commit", "squash: read first commit " + absentHash, func() error {
			_, err := NewCommitStore(repo).BuildSquashTree(ctx, []string{absentHash})
			return err
		}},
		{"squash of a treeless commit", "squash: read tree for " + treeless, func() error {
			_, err := NewCommitStore(repo).BuildSquashTree(ctx, []string{treeless})
			return err
		}},
		{"restore plan for a treeless commit", "restore diffs: target tree", func() error {
			_, _, err := repo.ComputeRestoreDiffs(treeless)
			return err
		}},
	}
	for _, read := range reads {
		t.Run(read.name, func(t *testing.T) {
			assert.ErrorContains(t, read.run(), read.want)
		})
	}
}
