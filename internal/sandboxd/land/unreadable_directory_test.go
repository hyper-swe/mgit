package land

import (
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/hyper-swe/mgit/internal/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A tree that names a directory the objects do not include has no complete
// file list, so it is refused.
// Refs: HSWE-49
func TestLandedFileSet_RefusesAnUnreadableDirectory(t *testing.T) {
	blob, blobHash := blobObject(t, "z\n")
	tree, treeHash := treeObject(t, []object.TreeEntry{
		{Name: "dir", Mode: filemode.Dir, Hash: plumbing.NewHash("1111111111111111111111111111111111111111")},
		{Name: "zeta.txt", Mode: filemode.Regular, Hash: plumbing.NewHash(blobHash)},
	})
	storer, err := poolStorer([]Object{blob, tree})
	require.NoError(t, err)

	files, err := landedFileSet(storer, treeHash)

	assert.ErrorIs(t, err, model.ErrLandVerificationFailed)
	assert.ErrorContains(t, err, `directory "dir" cannot be read`)
	assert.Empty(t, files)
}
