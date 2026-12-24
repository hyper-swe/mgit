package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// strayIn makes a store with a commit that no ref leads to.
func strayIn(t *testing.T) (dir, id string) {
	t.Helper()
	repo := initTestRepo(t)
	createCommitWithFile(t, repo, "one.txt", "one\n", "MGIT-1.1")
	head, err := repo.currentRef()
	require.NoError(t, err)
	c, err := repo.repo.CommitObject(head.Hash())
	require.NoError(t, err)
	id, err = repo.WriteRawObject(plumbing.CommitObject, []byte(fmt.Sprintf(
		"tree %s\nauthor a <a@mgit> 1700000000 +0000\ncommitter a <a@mgit> 1700000000 +0000\n\nstray\n", c.TreeHash)))
	require.NoError(t, err)
	return repo.Root(), id
}

// A power loss must not leave an empty ref file: with one, no list of refs can
// be read any more. So the ref is on the disk before it gets its name, and its
// name is on the disk before gc goes on. Refs: FR-12, FR-13.2
func TestGCStore_KeepRecorded_SyncsTheRefBeforeItHasItsName(t *testing.T) {
	dir, id := strayIn(t)
	f := &faults{}
	gc := gcStoreOn(t, dir, f)
	syncDisk := gc.sync
	gc.sync = func(path string) error {
		_ = f.change("sync " + filepath.Base(path))
		return syncDisk(path)
	}

	kept, err := gc.KeepRecorded(context.Background(), []string{id})

	require.NoError(t, err)
	assert.Equal(t, 1, kept.Refs)
	var order []string
	for _, name := range f.names {
		if name = filepath.ToSlash(name); !strings.HasPrefix(name, "mkdir ") {
			order = append(order, name)
		}
	}
	assert.Equal(t, []string{
		"create gc-new-pack/kept-ref", "write kept-ref", "sync kept-ref",
		"rename " + keptRefPrefix + id, "sync mgit-kept", "sync refs",
	}, order)
}

// Wherever the writing of a ref stops, the refs can be read, and the next gc
// keeps the commit.
func TestGCStore_KeepRecorded_StoppedAnywhere_RefsStayReadable(t *testing.T) {
	from, id := strayIn(t)
	at := 1
	for ; ; at++ {
		dir := copyStore(t, from)
		f := &faults{at: at, forGood: true}
		_, err := gcStoreOn(t, dir, f).KeepRecorded(context.Background(), []string{id})
		if f.count < at {
			require.NoError(t, err)
			break
		}
		require.ErrorIs(t, err, errDisk, f.names[at-1])
		_, err = reachedCommits(plainStore(dir))
		require.NoError(t, err, "refs after: %s", f.names[at-1])
		_, err = gcStoreOn(t, dir, &faults{}).KeepRecorded(context.Background(), []string{id})
		require.NoError(t, err, "the next gc after: %s", f.names[at-1])
		reached, err := reachedCommits(plainStore(dir))
		require.NoError(t, err)
		assert.True(t, reached[plumbing.NewHash(id)], "not kept after: %s", f.names[at-1])
	}
	require.Greater(t, at, 3, "the faults were not reached")
}

// A ref can lead to a tag object, which git writes with --git-dir=.mgit. gc
// keeps the tag and the commit that it names.
func TestGCStore_KeepRecorded_RefToATag_IsFollowed(t *testing.T) {
	dir, id := strayIn(t)
	repo, err := Open(dir, fixedClock())
	require.NoError(t, err)
	tag := id
	for _, target := range []string{"commit", "tag"} { // a tag, and a tag of that tag
		tag, err = repo.WriteRawObject(plumbing.TagObject, []byte(fmt.Sprintf(
			"object %s\ntype %s\ntag v1\ntagger a <a@mgit> 1700000000 +0000\n\nv1\n", tag, target)))
		require.NoError(t, err)
	}
	ref := plumbing.NewHashReference("refs/tags/v1", plumbing.NewHash(tag))
	require.NoError(t, repo.repo.Storer.SetReference(ref))
	gc := NewGCStore(repo)

	kept, err := gc.KeepRecorded(context.Background(), []string{id})

	require.NoError(t, err)
	assert.Zero(t, kept.Refs, "the tag leads to the commit already")
	require.NoError(t, gc.PackLooseObjects(context.Background(), true))
	assert.Empty(t, unreadable(dir, []plumbing.Hash{plumbing.NewHash(tag), plumbing.NewHash(id)}))
}

// gc names the file of a damaged object and says what can be done. When an old
// pack holds a good copy, doing it makes the next gc work.
func TestGCStore_PackLooseObjects_DamagedObject_SaysWhatToDo(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string // what the damaged file holds
		packed  bool   // an old pack holds a good copy
		advice  string
	}{
		{"unreadable, a pack has it", "no object", true, "move that file out of .mgit"},
		{"unreadable, nothing has it", "no object", false, "from a copy of .mgit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := initTestRepo(t)
			createCommitWithFile(t, repo, "one.txt", "one\n", "MGIT-1.1")
			if tc.packed {
				require.NoError(t, NewGCStore(repo).PackLooseObjects(context.Background(), true))
			}
			id := plumbing.ComputeHash(plumbing.BlobObject, []byte("one\n")).String()
			file := filepath.Join(repo.MgitDir(), "objects", id[:2], id[2:])
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
			_ = os.Chmod(file, 0o600) // the file is read-only when there is one
			require.NoError(t, os.WriteFile(file, []byte(tc.content), 0o600))
			before := filesBelow(t, filepath.Join(repo.MgitDir(), "objects"))

			err := gcStoreOn(t, repo.Root(), &faults{}).PackLooseObjects(context.Background(), true)

			require.Error(t, err)
			for _, want := range []string{id, file, "nothing was deleted", tc.advice} {
				assert.ErrorContains(t, err, want)
			}
			assert.Equal(t, before, filesBelow(t, filepath.Join(repo.MgitDir(), "objects")))
			if tc.packed {
				require.NoError(t, os.Remove(file))
				require.NoError(t, gcStoreOn(t, repo.Root(), &faults{}).PackLooseObjects(context.Background(), true))
				assert.Empty(t, unreadable(repo.Root(), []plumbing.Hash{plumbing.NewHash(id)}))
			}
		})
	}
}
