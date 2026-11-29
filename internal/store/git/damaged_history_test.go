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
)

// storeCommitObject stores a commit with the given tree and parents, whether
// or not the store holds them.
func storeCommitObject(t *testing.T, repo *Repository, message string, tree plumbing.Hash, parents ...plumbing.Hash) plumbing.Hash {
	t.Helper()
	sig := object.Signature{Name: "dev", Email: "dev@x", When: fixedClock()()}
	obj := repo.repo.Storer.NewEncodedObject()
	require.NoError(t, (&object.Commit{
		Author: sig, Committer: sig, Message: message,
		TreeHash: tree, ParentHashes: parents,
	}).Encode(obj))
	hash, err := repo.repo.Storer.SetEncodedObject(obj)
	require.NoError(t, err)
	return hash
}

// damagedHistory is a repository holding commits whose history is incomplete.
type damagedHistory struct {
	repo     *Repository
	good     plumbing.Hash // the readable branch tip
	goodTree plumbing.Hash
	treeless plumbing.Hash // a commit whose tree is absent
	orphan   plumbing.Hash // a readable commit whose parent is absent
	left     plumbing.Hash // readable, with the treeless commit as parent
	right    plumbing.Hash // a second such child
}

func newDamagedHistory(t *testing.T) damagedHistory {
	t.Helper()
	repo := initTestRepo(t)
	head, err := repo.Head()
	require.NoError(t, err)
	good := plumbing.NewHash(head)
	commit, err := repo.repo.CommitObject(good)
	require.NoError(t, err)
	h := damagedHistory{repo: repo, good: good, goodTree: commit.TreeHash}
	h.treeless = storeTreelessCommit(t, repo)
	h.orphan = storeCommitObject(t, repo, "parent is absent", h.goodTree, plumbing.NewHash(absentHash))
	h.left = storeCommitObject(t, repo, "left", h.goodTree, h.treeless)
	h.right = storeCommitObject(t, repo, "right", h.goodTree, h.treeless)
	return h
}

// A merge or fast-forward that cannot read what it needs must say so, and must
// leave the branch and the working files where they were.
// Refs: MGIT-9.2
func TestDamagedHistory_MergesFailAndMoveNothing(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		tip  func(damagedHistory) plumbing.Hash
		run  func(damagedHistory, string) error
		want func(damagedHistory) string
	}{
		{
			name: "merge from a commit without a tree",
			tip:  func(h damagedHistory) plumbing.Hash { return h.good },
			run: func(h damagedHistory, _ string) error {
				_, err := NewMergeStore(h.repo).CreateMergeCommit(ctx, "merge", h.treeless.String())
				return err
			},
			want: func(h damagedHistory) string { return "read tree for " + h.treeless.String() },
		},
		{
			name: "merge whose common base has no tree",
			tip:  func(h damagedHistory) plumbing.Hash { return h.left },
			run: func(h damagedHistory, _ string) error {
				_, err := NewMergeStore(h.repo).CreateMergeCommit(ctx, "merge", h.right.String())
				return err
			},
			want: func(h damagedHistory) string { return "read tree for " + h.treeless.String() },
		},
		{
			name: "fast-forward to a commit without a tree",
			tip:  func(h damagedHistory) plumbing.Hash { return h.good },
			run: func(h damagedHistory, branch string) error {
				return NewMergeStore(h.repo).FastForward(ctx, branch, h.treeless.String())
			},
			want: func(h damagedHistory) string { return "fast-forward: load tree for " + h.treeless.String() },
		},
		{
			name: "fast-forward from a tip without a tree",
			tip:  func(h damagedHistory) plumbing.Hash { return h.treeless },
			run: func(h damagedHistory, branch string) error {
				return NewMergeStore(h.repo).FastForward(ctx, branch, h.good.String())
			},
			want: func(damagedHistory) string { return "fast-forward: get HEAD tree" },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newDamagedHistory(t)
			file := filepath.Join(h.repo.Root(), "kept.txt")
			require.NoError(t, os.WriteFile(file, []byte("keep me\n"), 0o600))
			tip := tc.tip(h)
			branch := pointHeadAt(t, h.repo, tip)

			assert.ErrorContains(t, tc.run(h, branch.Short()), tc.want(h))

			ref, err := h.repo.repo.Storer.Reference(branch)
			require.NoError(t, err)
			assert.Equal(t, tip, ref.Hash(), "branch moved")
			got, err := os.ReadFile(file) //nolint:gosec // test path
			require.NoError(t, err)
			assert.Equal(t, "keep me\n", string(got))
		})
	}
}

// A question about history that cannot be answered is an error, never a "no"
// or an empty answer.
// Refs: MGIT-9.2
func TestDamagedHistory_QueriesReportTheFailure(t *testing.T) {
	ctx := context.Background()
	h := newDamagedHistory(t)
	good, treeless, orphan := h.good.String(), h.treeless.String(), h.orphan.String()
	child := storeCommitObject(t, h.repo, "child of a treeless commit", h.goodTree, h.treeless).String()
	merges := NewMergeStore(h.repo)
	diffs := NewDiffStore(h.repo)

	cases := []struct {
		name string
		want string
		run  func() error
	}{
		{"ancestry through an absent parent", "ancestor check", func() error {
			_, err := merges.IsAncestor(ctx, good, orphan)
			return err
		}},
		{"common base through an absent parent", "merge base", func() error {
			_, err := merges.MergeBase(ctx, orphan, good)
			return err
		}},
		{"listing history through an absent parent", "iterate commits", func() error {
			pointHeadAt(t, h.repo, h.orphan)
			defer pointHeadAt(t, h.repo, h.good)
			_, err := NewCommitStore(h.repo).ListCommits(ctx)
			return err
		}},
		{"conflicts with a left side without a tree", "merge conflict scan (left)", func() error {
			_, err := merges.ConflictingPaths(ctx, good, treeless, good)
			return err
		}},
		{"conflicts with a right side without a tree", "merge conflict scan (right)", func() error {
			_, err := merges.ConflictingPaths(ctx, good, good, treeless)
			return err
		}},
		{"patch to a commit without a tree", "tree", func() error {
			_, err := diffs.PatchBetween(ctx, good, treeless)
			return err
		}},
		{"squash over a parent without a tree", "squash: read tree for " + treeless, func() error {
			_, err := NewCommitStore(h.repo).BuildSquashTree(ctx, []string{good, child})
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.ErrorContains(t, tc.run(), tc.want)
		})
	}
}
