package gitref

import (
	"strings"
	"testing"

	gogit "github.com/go-git/go-git/v5"
	"github.com/stretchr/testify/require"
)

func TestExactSnapshotRequiresLocalCommit(t *testing.T) {
	dir := gitRepoWithCommit(t, "seed", "$Id$\r\n")
	repo, err := gogit.PlainOpen(dir)
	require.NoError(t, err)
	head, err := repo.Head()
	require.NoError(t, err)
	commit, err := repo.CommitObject(head.Hash())
	require.NoError(t, err)
	tree, err := commit.Tree()
	require.NoError(t, err)
	got, err := ExactSnapshot(dir, strings.ToUpper(head.Hash().String()))
	require.NoError(t, err)
	require.Equal(t, commit.TreeHash.String(), got.Tree)
	require.Equal(t, head.Hash().String(), got.Commit)
	require.Len(t, got.Files, 1)
	require.Equal(t, []byte("$Id$\r\n"), got.Files[0].Content)
	for _, bad := range []string{"HEAD", head.Hash().String()[:8], commit.TreeHash.String(), tree.Entries[0].Hash.String(), strings.Repeat("0", 40)} {
		_, err := ExactSnapshot(dir, bad)
		require.Errorf(t, err, "accepted %q", bad)
	}
}
