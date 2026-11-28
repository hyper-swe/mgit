package gitref

import (
	"sort"
	"testing"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/require"
)

// Encode tree entries directly: these names must be tested even on hosts
// whose filesystems cannot create them as distinct paths.
func TestExactSnapshotRefusalClasses(t *testing.T) {
	dir := gitRepoWithCommit(t, "seed", "tracked")
	repo, err := gogit.PlainOpen(dir)
	require.NoError(t, err)
	head, err := repo.Head()
	require.NoError(t, err)
	seed, err := repo.CommitObject(head.Hash())
	require.NoError(t, err)
	tree, err := seed.Tree()
	require.NoError(t, err)
	blob := tree.Entries[0].Hash
	storeTree := func(t *testing.T, entries []object.TreeEntry) plumbing.Hash {
		t.Helper()
		sort.Sort(object.TreeEntrySorter(entries))
		obj := repo.Storer.NewEncodedObject()
		require.NoError(t, (&object.Tree{Entries: entries}).Encode(obj))
		h, err := repo.Storer.SetEncodedObject(obj)
		require.NoError(t, err)
		return h
	}
	empty := storeTree(t, nil)
	file := func(name string) object.TreeEntry {
		return object.TreeEntry{Name: name, Mode: filemode.Regular, Hash: blob}
	}
	for _, tc := range []struct {
		name    string
		entries []object.TreeEntry
		reason  string
	}{
		{"case_fold", []object.TreeEntry{file("STRASSE"), file("Straße")}, "colliding tree entry"},
		{"nfc", []object.TreeEntry{file("café"), file("cafe\u0301")}, "colliding tree entry"},
		{"device", []object.TreeEntry{file("cOn.txt")}, "unrepresentable"},
		{"numbered_device", []object.TreeEntry{file("lPt².txt")}, "unrepresentable"},
		{"invalid_character", []object.TreeEntry{file("bad:name")}, "unrepresentable"},
		{"control_character", []object.TreeEntry{file("a\nb")}, "unrepresentable"},
		{"trailing_dot", []object.TreeEntry{file("end.")}, "unrepresentable"},
		{"trailing_space", []object.TreeEntry{file("end ")}, "unrepresentable"},
		{"git_metadata", []object.TreeEntry{file(".GiT")}, "unrepresentable"},
		{"managed_metadata", []object.TreeEntry{file(".MGiT")}, "unrepresentable"},
		{"link_parent", []object.TreeEntry{{Name: "parent", Mode: filemode.Symlink, Hash: blob}, file("parent/child")}, "unrepresentable"},
		{"gitlink", []object.TreeEntry{{Name: "sub", Mode: filemode.Submodule, Hash: head.Hash()}}, "unsupported mode"},
		{"empty_subtree", []object.TreeEntry{{Name: "empty", Mode: filemode.Dir, Hash: empty}}, "empty tree"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := *seed
			c.TreeHash = storeTree(t, tc.entries)
			obj := repo.Storer.NewEncodedObject()
			require.NoError(t, c.Encode(obj))
			h, err := repo.Storer.SetEncodedObject(obj)
			require.NoError(t, err)
			got, err := ExactSnapshot(dir, h.String())
			require.ErrorContains(t, err, tc.reason)
			require.Equal(t, FrozenSnapshot{}, got)
		})
	}
}
