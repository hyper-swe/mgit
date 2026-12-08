package git

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// MGIT-280: a tracked directory replaced by a file. Looking up a staged path
// under it fails with "not a directory", which is not the "does not exist" a
// deletion gives, so the commit failed instead of recording the deletion.

// directoryNowAFile commits x/a and x/b/c, then puts a file where x was.
func directoryNowAFile(t *testing.T) *Repository {
	t.Helper()
	repo := initTestRepo(t)
	writeAndCommit(t, repo, "MGIT-1", map[string]string{"x/a": "a\n", "x/b/c": "c\n", "keep.go": "k\n"})
	require.NoError(t, os.RemoveAll(filepath.Join(repo.Root(), "x")))
	writeFiles(t, repo, map[string]string{"x": "now a file\n"})
	return repo
}

func commitStaged(t *testing.T, repo *Repository) map[string]bool {
	t.Helper()
	_, err := NewCommitStore(repo).CreateCommit(context.Background(), makeTestModelCommit(t, "MGIT-1"))
	require.NoError(t, err)
	keys := treeKeys(t, repo)
	assertNoFileDirClash(t, keys)
	return keys
}

func TestCommit_AddAllAfterADirectoryBecameAFile_RecordsTheFileOnly(t *testing.T) {
	repo := directoryNowAFile(t)

	require.NoError(t, NewWorktreeStore(repo).Add(context.Background(), "."))
	assert.Equal(t, []string{"x", "x/a", "x/b/c"}, stagedNow(t, repo))

	assert.Equal(t, map[string]bool{"x": true, "keep.go": true}, commitStaged(t, repo))
}

// A path that now lies beyond a file can be added by name, as its deletion.
func TestAdd_AFileUnderADirectoryThatBecameAFile_StagesItsDeletion(t *testing.T) {
	repo := directoryNowAFile(t)

	require.NoError(t, NewWorktreeStore(repo).Add(context.Background(), "x/a"))
	assert.Equal(t, []string{"x/a"}, stagedNow(t, repo))

	keys := commitStaged(t, repo)
	assert.False(t, keys["x/a"])
	assert.True(t, keys["x/b/c"], "an entry that was not staged stays")
}

// So can a directory beyond the file: it stages the deletions under it.
func TestAdd_ADirectoryUnderADirectoryThatBecameAFile_StagesTheDeletionsUnderIt(t *testing.T) {
	repo := directoryNowAFile(t)

	require.NoError(t, NewWorktreeStore(repo).Add(context.Background(), "x/b"))
	assert.Equal(t, []string{"x/b/c"}, stagedNow(t, repo))

	keys := commitStaged(t, repo)
	assert.False(t, keys["x/b/c"])
	assert.True(t, keys["x/a"], "an entry that was not staged stays")
}

// A staging file can name a directory that now lies beyond a file. It is still
// refused as a directory, by name, with the way out.
func TestCommit_StagedDirectoryBeyondAFile_RefusedAsADirectory(t *testing.T) {
	repo := directoryNowAFile(t)
	require.NoError(t, repo.saveStaging(&stagingState{Paths: []string{"x/b"}}))

	_, err := NewCommitStore(repo).CreateCommit(context.Background(), makeTestModelCommit(t, "MGIT-1"))

	require.ErrorContains(t, err, "mgit restore --staged x/b")
}
