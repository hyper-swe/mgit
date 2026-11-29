package gittree

import (
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var absent = plumbing.NewHash("1111111111111111111111111111111111111111")

func store(t *testing.T, s *memory.Storage, entries ...object.TreeEntry) (*object.Tree, plumbing.Hash) {
	t.Helper()
	obj := s.NewEncodedObject()
	require.NoError(t, (&object.Tree{Entries: entries}).Encode(obj))
	hash, err := s.SetEncodedObject(obj)
	require.NoError(t, err)
	tree, err := object.GetTree(s, hash)
	require.NoError(t, err)
	return tree, hash
}

func dir(name string, hash plumbing.Hash) object.TreeEntry {
	return object.TreeEntry{Name: name, Mode: filemode.Dir, Hash: hash}
}

// Refs: HSWE-49
func TestCheck(t *testing.T) {
	s := memory.NewStorage()
	_, leaf := store(t, s, object.TreeEntry{Name: "f", Mode: filemode.Regular, Hash: absent})
	healthy, _ := store(t, s, dir("a", leaf), dir("b", leaf),
		object.TreeEntry{Name: "module", Mode: filemode.Submodule, Hash: absent})
	_, inner := store(t, s, dir("gone", absent))
	nested, _ := store(t, s, dir("a", leaf), dir("outer", inner))

	assert.NoError(t, Check(s, nil), "the empty tree")
	// Files and submodules are not directories: their objects are not read.
	assert.NoError(t, Check(s, healthy))

	err := Check(s, nested)
	assert.ErrorContains(t, err, `directory "outer/gone" cannot be read`)
	assert.ErrorIs(t, err, plumbing.ErrObjectNotFound)
}

// Refs: HSWE-49
func TestCheck_StopsAtTheDepthLimit(t *testing.T) {
	s := memory.NewStorage()
	tree, hash := store(t, s)
	for range maxDepth + 2 {
		tree, hash = store(t, s, dir("d", hash))
	}

	assert.ErrorIs(t, Check(s, tree), object.ErrMaxTreeDepth)
}
