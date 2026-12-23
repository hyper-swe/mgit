package worktreesync

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The guest's tree can hold an entry its listing does not name: one made since
// the listing, or one a disk that ignores letter case finds under another
// spelling. It is a conflict, with force too.
func TestCheckDestinations_RefusesAnEntryTheListingDoesNotName(t *testing.T) {
	guest := t.TempDir()
	writeTree(t, guest, map[string]string{"new.txt": "GUEST", "listed.txt": "V1"})
	listing := Manifest{"listed.txt": {}}
	plan := Plan{Update: []string{"absent.txt", "listed.txt", "new.txt"}, forced: true}

	got, err := checkDestinations(guest, plan, listing)

	require.NoError(t, err)
	assert.Equal(t, []string{"absent.txt", "listed.txt"}, got.Update)
	assert.Equal(t, []Conflict{{Path: "new.txt", Reason: ReasonNotListed, Fixed: true}}, got.Conflicts)
	assert.True(t, got.Blocked(), "force does not override it")
	assert.Nil(t, got.Overridden())
	require.ErrorIs(t, Apply(t.TempDir(), guest, got), ErrConflict)
}

// A second hard link stands in for a disk that finds one file under two
// spellings: the host's rename deletes the old name first, so it still syncs.
func TestCheckDestinations_AllowsARenameThatChangesOnlyCase(t *testing.T) {
	guest := t.TempDir()
	writeTree(t, guest, map[string]string{"README.md": "TEXT"})
	if err := os.Link(filepath.Join(guest, "README.md"), filepath.Join(guest, "Readme.md")); err != nil {
		require.ErrorIs(t, err, os.ErrExist, "only a disk that ignores letter case has the name already")
	}
	plan := Plan{Update: []string{"Readme.md"}, Delete: []string{"README.md"}}

	got, err := checkDestinations(guest, plan, Manifest{"README.md": {}})

	require.NoError(t, err)
	assert.Equal(t, plan, got)
}

func TestCheckDestinations_AMissingTreeHasNothingInTheWay(t *testing.T) {
	plan := Plan{Update: []string{"a.txt"}}

	got, err := checkDestinations(filepath.Join(t.TempDir(), "never"), plan, Manifest{})

	require.NoError(t, err)
	assert.Equal(t, plan, got)
}

// A refusal force cannot resolve must not advise force as the way out.
func TestConflictError_DoesNotOfferForceWhereItDoesNotHelp(t *testing.T) {
	err := &ConflictError{Conflicts: []Conflict{{Path: "pkg/a.txt", Reason: ReasonFolderReplaced, Fixed: true}}}

	assert.Contains(t, err.Error(), "pkg/a.txt")
	assert.Contains(t, err.Error(), "nothing was written")
	assert.NotContains(t, err.Error(), "use mgit sandbox sync")
	assert.Contains(t, err.Error(), "undo the host change", "no command runs in the guest until then")
}

// The way out the refusal names: with the host change undone, sync has nothing
// to write there, so commands run again and the guest can be repaired.
func TestSync_UndoingTheHostChangeEndsTheRefusal(t *testing.T) {
	f := newFolderFixture(t)
	_, linkText := otherFolder(t, f, false)
	replaceWithLink(t, f, linkText)
	writeTree(t, f.worktree, map[string]string{"pkg/a.txt": "V2"})
	_, err := f.sync(false)
	require.ErrorIs(t, err, ErrConflict)

	writeTree(t, f.worktree, map[string]string{"pkg/a.txt": "V1"})
	_, err = f.sync(false)
	require.NoError(t, err)

	pkg := filepath.Join(f.guestTree, "pkg")
	require.NoError(t, os.Remove(pkg))
	require.NoError(t, os.Rename(filepath.Join(f.guestTree, "pkg-moved"), pkg))
	writeTree(t, f.worktree, map[string]string{"pkg/a.txt": "V2"})
	_, err = f.sync(false)
	require.NoError(t, err)
	assert.Equal(t, "V2", readFile(t, filepath.Join(pkg, "a.txt")))
}
