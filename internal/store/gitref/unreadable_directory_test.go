package gitref

import (
	"testing"
	"time"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Reading the project's committed files must fail when a directory cannot be
// read, never answer with the files listed before it.
// Refs: HSWE-49
func TestCommittedReads_ReportAnUnreadableDirectory(t *testing.T) {
	dir := gitRepoWithCommit(t, "zeta.txt", "z\n")
	repo, err := gogit.PlainOpen(dir)
	require.NoError(t, err)
	head, err := repo.Head()
	require.NoError(t, err)
	commit, err := repo.CommitObject(head.Hash())
	require.NoError(t, err)
	tree, err := commit.Tree()
	require.NoError(t, err)

	damaged := &object.Tree{Entries: append([]object.TreeEntry{
		{Name: "dir", Mode: filemode.Dir, Hash: plumbing.NewHash("1111111111111111111111111111111111111111")},
	}, tree.Entries...)}
	treeObj := repo.Storer.NewEncodedObject()
	require.NoError(t, damaged.Encode(treeObj))
	treeHash, err := repo.Storer.SetEncodedObject(treeObj)
	require.NoError(t, err)
	sig := object.Signature{Name: "dev", Email: "dev@x", When: time.Unix(0, 0).UTC()}
	commitObj := repo.Storer.NewEncodedObject()
	require.NoError(t, (&object.Commit{
		Author: sig, Committer: sig, Message: "a directory is absent",
		TreeHash: treeHash, ParentHashes: []plumbing.Hash{head.Hash()},
	}).Encode(commitObj))
	commitHash, err := repo.Storer.SetEncodedObject(commitObj)
	require.NoError(t, err)
	require.NoError(t, repo.Storer.SetReference(plumbing.NewHashReference(head.Name(), commitHash)))

	const want = `directory "dir" cannot be read`
	_, err = CommittedBlobs(dir)
	assert.ErrorContains(t, err, want, "committed blobs")
	assert.ErrorIs(t, err, ErrUnsupportedGitState)
	_, _, err = CommittedFiles(dir)
	assert.ErrorContains(t, err, want, "committed files")
	_, err = CommittedSnapshotFiles(dir)
	assert.ErrorContains(t, err, want, "committed snapshot")
}
