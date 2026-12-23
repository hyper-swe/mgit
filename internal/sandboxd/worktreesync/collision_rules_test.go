package worktreesync

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// removeAll removes the named entries of root one by one, in the order given.
func removeAll(t *testing.T, root string, rels ...string) {
	t.Helper()
	for _, rel := range rels {
		require.NoError(t, os.Remove(filepath.Join(root, rel)))
	}
}

// TestSync_AHostFolderAndAFileMayTradePlaces: what is in the way goes first when
// all of it was delivered, is unchanged, and is deleted by the same sync.
func TestSync_AHostFolderAndAFileMayTradePlaces(t *testing.T) {
	folder := map[string]string{"0-first.txt": "V1", "thing/a.txt": "V1", "thing/deep/b.txt": "V1"}
	folderToFile := func(t *testing.T, f fixture) {
		removeAll(t, f.worktree, "thing/deep/b.txt", "thing/deep", "thing/a.txt", "thing")
		writeTree(t, f.worktree, map[string]string{"0-first.txt": "V2", "thing": "FILE"})
	}
	t.Run("a_folder_becomes_a_file", func(t *testing.T) {
		f := newFixture(t, folder)
		folderToFile(t, f)

		_, err := f.sync(false)

		require.NoError(t, err)
		assert.Equal(t, "FILE", readFile(t, filepath.Join(f.guestTree, "thing")))
	})
	t.Run("a_folder_with_a_guest_file_is_kept", func(t *testing.T) {
		f := newFixture(t, folder)
		writeTree(t, f.guestTree, map[string]string{"thing/deep/mine.txt": "GUEST"})
		folderToFile(t, f)
		before := listTree(t, f.guestTree)

		_, err := f.sync(false)

		require.ErrorIs(t, err, ErrConflict)
		assert.Contains(t, err.Error(), "thing")
		assert.Equal(t, before, listTree(t, f.guestTree))
	})
	t.Run("a_file_becomes_a_folder", func(t *testing.T) {
		f := newFixture(t, map[string]string{"thing": "FILE"})
		removeAll(t, f.worktree, "thing")
		writeTree(t, f.worktree, map[string]string{"thing/deep/b.txt": "NEW"})

		_, err := f.sync(false)

		require.NoError(t, err)
		assert.Equal(t, "NEW", readFile(t, filepath.Join(f.guestTree, "thing", "deep", "b.txt")))
	})
	t.Run("a_file_the_guest_edited_is_kept", func(t *testing.T) {
		f := newFixture(t, map[string]string{"thing": "FILE"})
		writeTree(t, f.guestTree, map[string]string{"thing": "GUEST"})
		removeAll(t, f.worktree, "thing")
		writeTree(t, f.worktree, map[string]string{"thing/b.txt": "NEW"})

		_, err := f.sync(false)

		require.ErrorIs(t, err, ErrConflict)
		assert.Equal(t, "GUEST", readFile(t, filepath.Join(f.guestTree, "thing")))
	})
}

// TestSync_KeepsAnEntryTheGuestMakesAfterTheCheck: a path the guest did not have
// is created, never opened, so an entry made there meanwhile keeps its content.
func TestSync_KeepsAnEntryTheGuestMakesAfterTheCheck(t *testing.T) {
	for name, host := range map[string]func(t *testing.T, path string){
		"the_host_adds_a_file": func(t *testing.T, path string) {
			require.NoError(t, os.WriteFile(path, []byte("HOST"), 0o600))
		},
		"the_host_adds_a_link": func(t *testing.T, path string) {
			require.NoError(t, os.Symlink("app.go", path))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, map[string]string{"app.go": "V1"})
			host(t, filepath.Join(f.worktree, "new.txt"))
			recordBefore, err := LoadManifest(f.stateDir)
			require.NoError(t, err)
			withApply(t, func(staged, guest string, plan Plan) error {
				writeTree(t, guest, map[string]string{"new.txt": "GUEST"})
				return Apply(staged, guest, plan)
			})

			_, err = f.sync(false)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "new.txt")
			assert.Equal(t, "GUEST", readFile(t, filepath.Join(f.guestTree, "new.txt")))
			recordAfter, err := LoadManifest(f.stateDir)
			require.NoError(t, err)
			assert.Equal(t, recordBefore, recordAfter)
		})
	}
}

// TestSync_OneConflictStopsEverything: a clean update and a clean deletion
// beside a conflict are not applied either.
func TestSync_OneConflictStopsEverything(t *testing.T) {
	f := newFixture(t, map[string]string{"clean.txt": "V1", "gone.txt": "V1", "both.txt": "V1"})
	writeTree(t, f.guestTree, map[string]string{"both.txt": "GUEST"})
	writeTree(t, f.worktree, map[string]string{"clean.txt": "V2", "both.txt": "HOST"})
	removeAll(t, f.worktree, "gone.txt")
	treeBefore := listTree(t, f.guestTree)
	recordBefore, err := LoadManifest(f.stateDir)
	require.NoError(t, err)

	_, err = f.sync(false)

	require.ErrorIs(t, err, ErrConflict)
	assert.Equal(t, treeBefore, listTree(t, f.guestTree))
	recordAfter, err := LoadManifest(f.stateDir)
	require.NoError(t, err)
	assert.Equal(t, recordBefore, recordAfter)
}

// TestSync_AHalfWrittenFileIsNamedByTheNextSync: a failure during a write leaves
// the record alone, so the next sync sees the difference and names the file.
func TestSync_AHalfWrittenFileIsNamedByTheNextSync(t *testing.T) {
	f := newFixture(t, map[string]string{"app.go": "V1"})
	writeTree(t, f.worktree, map[string]string{"app.go": "VERSION TWO"})
	recordBefore, err := LoadManifest(f.stateDir)
	require.NoError(t, err)
	stopped := errors.New("stopped halfway")
	withApply(t, func(_, guest string, _ Plan) error {
		writeTree(t, guest, map[string]string{"app.go": "VERSI"})
		return stopped
	})
	_, err = f.sync(false)
	require.ErrorIs(t, err, stopped)
	recordAfter, err := LoadManifest(f.stateDir)
	require.NoError(t, err)
	assert.Equal(t, recordBefore, recordAfter)
	applyPlan = Apply

	_, err = f.sync(false)

	require.ErrorIs(t, err, ErrConflict)
	assert.Contains(t, err.Error(), "app.go")
}

// TestSync_AGuestHardLinkFollowsTheDeliveredFile pins a known limit: a file is
// rewritten in place, so a second name the guest gave it changes with it.
func TestSync_AGuestHardLinkFollowsTheDeliveredFile(t *testing.T) {
	f := newFixture(t, map[string]string{"app.go": "V1"})
	require.NoError(t, os.Link(filepath.Join(f.guestTree, "app.go"), filepath.Join(f.guestTree, "copy.go")))
	writeTree(t, f.worktree, map[string]string{"app.go": "V2"})

	_, err := f.sync(false)

	require.NoError(t, err)
	assert.Equal(t, "V2", readFile(t, filepath.Join(f.guestTree, "copy.go")))
}
