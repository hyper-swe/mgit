package branchguard_test

import (
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/hyper-swe/mgit/internal/branchguard"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The files another branch brings in cannot be listed from a tree with an
// unreadable directory, so the check fails instead of naming only some.
// Refs: HSWE-49
func TestCheck_ReportsAnUnreadableDirectory(t *testing.T) {
	f := newFixture(t)
	base := f.commit("base", "zeta.txt")
	baseCommit, err := f.repo.CommitObject(base)
	require.NoError(t, err)
	baseTree, err := baseCommit.Tree()
	require.NoError(t, err)

	store := func(encode func(plumbing.EncodedObject) error) plumbing.Hash {
		obj := f.repo.Storer.NewEncodedObject()
		require.NoError(t, encode(obj))
		hash, err := f.repo.Storer.SetEncodedObject(obj)
		require.NoError(t, err)
		return hash
	}
	tree := store((&object.Tree{Entries: append([]object.TreeEntry{
		{Name: "dir", Mode: filemode.Dir, Hash: plumbing.NewHash("1111111111111111111111111111111111111111")},
	}, baseTree.Entries...)}).Encode)
	commit := func(msg string, parent plumbing.Hash) plumbing.Hash {
		sig := object.Signature{Name: "Test", Email: "test@example.com", When: time.Date(2026, 8, 19, 13, 0, 0, 0, time.UTC)}
		return store((&object.Commit{
			Author: sig, Committer: sig, Message: msg, TreeHash: tree, ParentHashes: []plumbing.Hash{parent},
		}).Encode)
	}
	shared := commit("on the other branch", base)
	mine := commit("my own work", shared)
	for name, hash := range map[string]plumbing.Hash{"feat/other": shared, "fix/mine": mine} {
		require.NoError(t, f.repo.Storer.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName(name), hash)))
	}

	_, err = branchguard.Check(f.repo, branchguard.Options{Branch: "fix/mine"})

	assert.ErrorContains(t, err, `directory "dir" cannot be read`)
}

// Each commit's files are found by comparing it with its parent, so a parent
// with an unreadable directory fails the check even when the commit's own tree
// is whole. Here only the base branch's tip is damaged.
// Refs: HSWE-49
func TestCheck_ReportsAnUnreadableDirectoryInAParent(t *testing.T) {
	f := newFixture(t)
	base := f.commit("base", "zeta.txt")
	baseCommit, err := f.repo.CommitObject(base)
	require.NoError(t, err)
	baseTree, err := baseCommit.Tree()
	require.NoError(t, err)

	store := func(encode func(plumbing.EncodedObject) error) plumbing.Hash {
		obj := f.repo.Storer.NewEncodedObject()
		require.NoError(t, encode(obj))
		hash, err := f.repo.Storer.SetEncodedObject(obj)
		require.NoError(t, err)
		return hash
	}
	damaged := store((&object.Tree{Entries: append([]object.TreeEntry{
		{Name: "dir", Mode: filemode.Dir, Hash: plumbing.NewHash("1111111111111111111111111111111111111111")},
	}, baseTree.Entries...)}).Encode)
	commit := func(msg string, tree, parent plumbing.Hash) plumbing.Hash {
		sig := object.Signature{Name: "Test", Email: "test@example.com", When: time.Date(2026, 8, 19, 13, 0, 0, 0, time.UTC)}
		return store((&object.Commit{
			Author: sig, Committer: sig, Message: msg, TreeHash: tree, ParentHashes: []plumbing.Hash{parent},
		}).Encode)
	}
	mainTip := commit("damaged base tip", damaged, base)
	shared := commit("on the other branch", baseTree.Hash, mainTip)
	mine := commit("my own work", baseTree.Hash, shared)
	require.NoError(t, f.repo.Storer.SetReference(plumbing.NewHashReference(plumbing.Main, mainTip)))
	for name, hash := range map[string]plumbing.Hash{"feat/other": shared, "fix/mine": mine} {
		require.NoError(t, f.repo.Storer.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName(name), hash)))
	}

	_, err = branchguard.Check(f.repo, branchguard.Options{Branch: "fix/mine"})

	assert.ErrorContains(t, err, `directory "dir" cannot be read`)
}
