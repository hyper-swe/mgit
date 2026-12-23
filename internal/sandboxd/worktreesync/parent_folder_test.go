package worktreesync

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Sync delivers a path only through real folders of the guest's tree. These
// tests hold that rule for each kind of change, before the first write and
// again at the write itself.

// listTree describes every entry under root: its type and permission bits, and
// its content or link text. Two equal listings mean nothing was changed.
func listTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		desc := info.Mode().String()
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			desc += " -> " + target
		case info.Mode().IsRegular():
			data, err := os.ReadFile(path) //nolint:gosec // a t.TempDir path this test wrote
			if err != nil {
				return err
			}
			desc += " " + string(data)
		}
		out[rel] = desc
		return nil
	}))
	return out
}

// folderKinds are the two places a replaced folder can lead: out of the guest's
// tree, or to another folder inside it that holds work not landed yet.
var folderKinds = []struct {
	name   string
	inside bool
}{{"to_a_folder_outside_the_tree", false}, {"to_another_folder_in_the_tree", true}}

// otherFolder makes a folder with files of the same names as the delivered
// ones, and returns it with the link text that reaches it from the tree's top.
func otherFolder(t *testing.T, f fixture, inside bool) (dir, linkText string) {
	t.Helper()
	dir, linkText = filepath.Join(f.guestTree, "mine"), "mine"
	if !inside {
		dir = filepath.Join(t.TempDir(), "elsewhere")
		linkText = dir
	}
	writeTree(t, dir, map[string]string{"a.txt": "KEEP-A", "b.txt": "KEEP-B", "alias": "KEEP-ALIAS"})
	return dir, linkText
}

// replaceWithLink puts a link where the guest's folder pkg was.
func replaceWithLink(t *testing.T, f fixture, linkText string) {
	t.Helper()
	pkg := filepath.Join(f.guestTree, "pkg")
	require.NoError(t, os.Rename(pkg, filepath.Join(f.guestTree, "pkg-moved")))
	require.NoError(t, os.Symlink(linkText, pkg))
}

func newFolderFixture(t *testing.T) fixture {
	t.Helper()
	return newFixture(t, map[string]string{"0-first.txt": "V1", "pkg/a.txt": "V1", "pkg/b.txt": "V1"})
}

// TestSync_RefusesAPathWhoseFolderIsNowALink covers the state sync finds: the
// path is named as a conflict, with or without force, and nothing is written,
// not even the paths that are fine by themselves.
func TestSync_RefusesAPathWhoseFolderIsNowALink(t *testing.T) {
	for _, kind := range folderKinds {
		for _, force := range []bool{false, true} {
			name := kind.name
			if force {
				name += "_with_force"
			}
			t.Run(name, func(t *testing.T) {
				f := newFolderFixture(t)
				other, linkText := otherFolder(t, f, kind.inside)
				replaceWithLink(t, f, linkText)
				writeTree(t, f.worktree, map[string]string{
					"0-first.txt": "V2", "pkg/a.txt": "V2", "pkg/new.txt": "NEW", "pkg/deep/er.txt": "NEW"})
				require.NoError(t, os.Chmod(filepath.Join(f.worktree, "pkg", "b.txt"), 0o700)) //nolint:gosec // the mode change is the edit under test
				require.NoError(t, os.Symlink("a.txt", filepath.Join(f.worktree, "pkg", "alias")))
				otherBefore, guestBefore := listTree(t, other), listTree(t, f.guestTree)
				recordBefore, err := LoadManifest(f.stateDir)
				require.NoError(t, err)

				res, err := f.sync(force)

				assert.Equal(t, otherBefore, listTree(t, other), "the other folder must be unchanged")
				assert.Equal(t, guestBefore, listTree(t, f.guestTree), "nothing may be written when a path is refused")
				recordAfter, loadErr := LoadManifest(f.stateDir)
				require.NoError(t, loadErr)
				assert.Equal(t, recordBefore, recordAfter, "a refused sync must not move the record")
				assert.False(t, res.Changed())
				var conflict *ConflictError
				require.True(t, errors.As(err, &conflict), "want a named conflict, got: %v", err)
				for _, path := range []string{"pkg/a.txt", "pkg/alias", "pkg/b.txt", "pkg/deep/er.txt", "pkg/new.txt"} {
					assert.Contains(t, err.Error(), path)
				}
			})
		}
	}
}

// TestSync_DryRun_NamesAPathWhoseFolderIsNowALink: a query must predict the
// refusal, also for a forced sync.
func TestSync_DryRun_NamesAPathWhoseFolderIsNowALink(t *testing.T) {
	for name, force := range map[string]bool{"plain": false, "with_force": true} {
		t.Run(name, func(t *testing.T) {
			f := newFolderFixture(t)
			_, linkText := otherFolder(t, f, false)
			replaceWithLink(t, f, linkText)
			writeTree(t, f.worktree, map[string]string{"pkg/a.txt": "V2"})

			res, err := f.dryRun(force)

			require.NoError(t, err)
			assert.True(t, res.Blocked, "a real sync would be refused")
			assert.Empty(t, res.Overridden, "a refused sync overwrites nothing")
			require.Len(t, res.Conflicts, 1)
			assert.Equal(t, "pkg/a.txt", res.Conflicts[0].Path)
		})
	}
}

// TestSync_RefusesAPathWhoseFolderIsNowAFile: a file where a folder was is
// refused before the first write too.
func TestSync_RefusesAPathWhoseFolderIsNowAFile(t *testing.T) {
	f := newFolderFixture(t)
	pkg := filepath.Join(f.guestTree, "pkg")
	require.NoError(t, os.Rename(pkg, filepath.Join(f.guestTree, "pkg-moved")))
	require.NoError(t, os.WriteFile(pkg, []byte("GUEST"), 0o600))
	writeTree(t, f.worktree, map[string]string{"0-first.txt": "V2", "pkg/a.txt": "V2"})
	before := listTree(t, f.guestTree)

	_, err := f.sync(false)

	assert.Equal(t, before, listTree(t, f.guestTree))
	require.ErrorIs(t, err, ErrConflict)
	assert.Contains(t, err.Error(), "pkg/a.txt")
}

// TestSync_RefusesAFileWhereTheGuestHasAFolderWithFiles: the refusal comes
// before the first write and names the path.
func TestSync_RefusesAFileWhereTheGuestHasAFolderWithFiles(t *testing.T) {
	f := newFolderFixture(t)
	writeTree(t, f.guestTree, map[string]string{"thing/work.txt": "GUEST"})
	writeTree(t, f.worktree, map[string]string{"0-first.txt": "V2", "thing": "HOST"})
	before := listTree(t, f.guestTree)

	_, err := f.sync(false)

	assert.Equal(t, before, listTree(t, f.guestTree))
	require.ErrorIs(t, err, ErrConflict)
	assert.Contains(t, err.Error(), "thing")
}

// TestSync_WritesNothingThroughAFolderReplacedAfterTheCheck replaces the folder
// after the plan was made and checked, right before it is applied. Each row is
// one kind of write.
func TestSync_WritesNothingThroughAFolderReplacedAfterTheCheck(t *testing.T) {
	rows := []struct {
		name   string
		change func(t *testing.T, pkg string)
	}{
		{"an_edited_file", func(t *testing.T, pkg string) {
			writeTree(t, pkg, map[string]string{"a.txt": "V2"})
		}},
		{"a_changed_mode", func(t *testing.T, pkg string) {
			require.NoError(t, os.Chmod(filepath.Join(pkg, "a.txt"), 0o700)) //nolint:gosec // the mode change is the edit under test
		}},
		{"a_new_file", func(t *testing.T, pkg string) {
			writeTree(t, pkg, map[string]string{"new.txt": "NEW"})
		}},
		{"a_new_folder", func(t *testing.T, pkg string) {
			writeTree(t, pkg, map[string]string{"deep/er.txt": "NEW"})
		}},
		{"a_new_link", func(t *testing.T, pkg string) {
			require.NoError(t, os.Symlink("a.txt", filepath.Join(pkg, "alias")))
		}},
		{"a_file_that_became_a_link", func(t *testing.T, pkg string) {
			require.NoError(t, os.Remove(filepath.Join(pkg, "b.txt")))
			require.NoError(t, os.Symlink("a.txt", filepath.Join(pkg, "b.txt")))
		}},
		{"a_deleted_file", func(t *testing.T, pkg string) {
			require.NoError(t, os.Remove(filepath.Join(pkg, "a.txt")))
		}},
	}
	for _, kind := range folderKinds {
		for _, row := range rows {
			t.Run(kind.name+"/"+row.name, func(t *testing.T) {
				f := newFolderFixture(t)
				other, linkText := otherFolder(t, f, kind.inside)
				row.change(t, filepath.Join(f.worktree, "pkg"))
				before := listTree(t, other)
				recordBefore, err := LoadManifest(f.stateDir)
				require.NoError(t, err)
				applied := false
				withApply(t, func(staged, guest string, plan Plan) error {
					applied = true
					replaceWithLink(t, f, linkText)
					return Apply(staged, guest, plan)
				})

				_, err = f.sync(false)

				require.True(t, applied, "the folder must be replaced after the check, or this tests nothing")
				assert.Equal(t, before, listTree(t, other), "the other folder must be unchanged")
				require.ErrorIs(t, err, ErrUnsafePath)
				recordAfter, err := LoadManifest(f.stateDir)
				require.NoError(t, err)
				assert.Equal(t, recordBefore, recordAfter)
			})
		}
	}
}

// TestSync_AHostFolderAndALinkMayTradePlaces: the host may turn a link into a
// folder and back. The old entry goes first, and nothing is written through it.
func TestSync_AHostFolderAndALinkMayTradePlaces(t *testing.T) {
	t.Run("a_link_becomes_a_folder", func(t *testing.T) {
		f := newFixture(t, map[string]string{"real/a.txt": "REAL"})
		require.NoError(t, os.Symlink("real", filepath.Join(f.worktree, "pkg")))
		_, err := f.sync(false)
		require.NoError(t, err)
		require.NoError(t, os.Remove(filepath.Join(f.worktree, "pkg")))
		writeTree(t, f.worktree, map[string]string{"pkg/a.txt": "OWN"})

		_, err = f.sync(false)

		assert.Equal(t, "REAL", readFile(t, filepath.Join(f.guestTree, "real", "a.txt")))
		require.NoError(t, err)
		assert.True(t, lstatMode(t, filepath.Join(f.guestTree, "pkg")).IsDir())
		assert.Equal(t, "OWN", readFile(t, filepath.Join(f.guestTree, "pkg", "a.txt")))
	})
	t.Run("a_folder_becomes_a_link", func(t *testing.T) {
		f := newFixture(t, map[string]string{"real/a.txt": "REAL", "pkg/a.txt": "OWN"})
		require.NoError(t, os.Remove(filepath.Join(f.worktree, "pkg", "a.txt")))
		require.NoError(t, os.Remove(filepath.Join(f.worktree, "pkg")))
		require.NoError(t, os.Symlink("real", filepath.Join(f.worktree, "pkg")))

		_, err := f.sync(false)

		require.NoError(t, err)
		target, err := os.Readlink(filepath.Join(f.guestTree, "pkg"))
		require.NoError(t, err)
		assert.Equal(t, "real", target)
		assert.Equal(t, "REAL", readFile(t, filepath.Join(f.guestTree, "real", "a.txt")))
	})
}

// TestSync_OrdinaryDeliveryIsUnchanged is the control for the refusals above:
// an edited file keeps its inode, new folders are made, and a link the guest
// made elsewhere stops nothing.
func TestSync_OrdinaryDeliveryIsUnchanged(t *testing.T) {
	f := newFolderFixture(t)
	require.NoError(t, os.Symlink("pkg", filepath.Join(f.guestTree, "guest-link")))
	edited := filepath.Join(f.guestTree, "pkg", "a.txt")
	before, err := os.Stat(edited)
	require.NoError(t, err)
	writeTree(t, f.worktree, map[string]string{"pkg/a.txt": "V2", "x/y/z.txt": "NEW"})

	res, err := f.sync(false)

	require.NoError(t, err)
	assert.Equal(t, []string{"pkg/a.txt", "x/y/z.txt"}, res.Updated)
	after, err := os.Stat(edited)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after), "an edited file must keep its inode")
	assert.Equal(t, "V2", readFile(t, edited))
	assert.Equal(t, "NEW", readFile(t, filepath.Join(f.guestTree, "x", "y", "z.txt")))
}

// needDiskThatIgnoresCase skips on a disk where Name and name are two files.
func needDiskThatIgnoresCase(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Name"), nil, 0o600))
	if _, err := os.Lstat(filepath.Join(dir, "name")); err != nil {
		t.Skip("NOT CHECKED here: this disk tells upper and lower case apart")
	}
}

// TestSync_NamesThatDifferOnlyInCase runs where the disk ignores letter case.
func TestSync_NamesThatDifferOnlyInCase(t *testing.T) {
	needDiskThatIgnoresCase(t)
	t.Run("a_guest_file_is_kept", func(t *testing.T) {
		f := newFolderFixture(t)
		writeTree(t, f.guestTree, map[string]string{"README.md": "GUEST"})
		writeTree(t, f.worktree, map[string]string{"Readme.md": "HOST"})

		_, err := f.sync(false)

		assert.Equal(t, "GUEST", readFile(t, filepath.Join(f.guestTree, "README.md")))
		require.ErrorIs(t, err, ErrConflict)
		assert.Contains(t, err.Error(), "Readme.md")
	})
	t.Run("a_host_rename_still_syncs", func(t *testing.T) {
		f := newFixture(t, map[string]string{"README.md": "TEXT"})
		require.NoError(t, os.Rename(filepath.Join(f.worktree, "README.md"), filepath.Join(f.worktree, "Readme.md")))

		_, err := f.sync(false)

		require.NoError(t, err)
		names := strings.Join(listNames(t, f.guestTree), " ")
		assert.Contains(t, names, "Readme.md")
		assert.NotContains(t, names, "README.md")
	})
}

// TestSync_AFolderRenamedOnlyInCase runs where the disk ignores letter case.
func TestSync_AFolderRenamedOnlyInCase(t *testing.T) {
	needDiskThatIgnoresCase(t)
	setup := func(t *testing.T) fixture {
		f := newFixture(t, map[string]string{"top/Dir/a.txt": "A", "top/Dir/Sub/b.txt": "B"})
		require.NoError(t, os.Rename(filepath.Join(f.worktree, "top", "Dir"), filepath.Join(f.worktree, "top", "dir")))
		return f
	}
	t.Run("syncs", func(t *testing.T) {
		f := setup(t)

		_, err := f.sync(false)

		require.NoError(t, err)
		assert.Equal(t, []string{"dir"}, listNames(t, filepath.Join(f.guestTree, "top")))
		assert.Equal(t, "B", readFile(t, filepath.Join(f.guestTree, "top", "dir", "Sub", "b.txt")))
		again, err := f.sync(false)
		require.NoError(t, err)
		assert.True(t, again.Skipped)
	})
	t.Run("a_guest_file_in_it_is_kept", func(t *testing.T) {
		f := setup(t)
		writeTree(t, f.guestTree, map[string]string{"top/Dir/own.txt": "GUEST"})
		before := listTree(t, f.guestTree)

		for _, force := range []bool{false, true} {
			_, err := f.sync(force)

			assert.Equal(t, before, listTree(t, f.guestTree), "nothing is written")
			var conflict *ConflictError
			require.ErrorAs(t, err, &conflict)
			assert.True(t, hasFixed(conflict.Conflicts))
			assert.Contains(t, err.Error(), "top/dir/a.txt")
		}
	})
	t.Run("a_folder_the_guest_renamed", func(t *testing.T) {
		f := newFixture(t, map[string]string{"Dir/a.txt": "A"})
		require.NoError(t, os.Rename(filepath.Join(f.guestTree, "Dir"), filepath.Join(f.guestTree, "dir")))
		writeTree(t, f.worktree, map[string]string{"Dir/new.txt": "NEW"})

		_, err := f.sync(false)

		assert.Equal(t, []string{"a.txt"}, listNames(t, filepath.Join(f.guestTree, "dir")))
		require.ErrorIs(t, err, ErrConflict)
	})
}

// TestSync_SaysTrulyWhatForceDoes: the guest edited an entry that the host
// replaced with one of another kind. Force discards that edit and reports it, so
// the refusal before it must not say that force changes nothing.
func TestSync_SaysTrulyWhatForceDoes(t *testing.T) {
	rows := []struct {
		name, edited string
		before, host map[string]string
		written      string
	}{
		{"a_file_becomes_a_folder", "thing", map[string]string{"thing": "OLD"}, map[string]string{"thing/b.txt": "NEW"}, "thing/b.txt"},
		{"a_folder_becomes_a_file", "thing/a.txt", map[string]string{"thing/a.txt": "OLD"}, map[string]string{"thing": "NEW"}, "thing"},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			f := newFixture(t, row.before)
			writeTree(t, f.guestTree, map[string]string{row.edited: "GUEST"})
			require.NoError(t, os.Remove(filepath.Join(f.worktree, row.edited)))
			if row.edited != "thing" {
				require.NoError(t, os.Remove(filepath.Join(f.worktree, "thing")))
			}
			writeTree(t, f.worktree, row.host)

			_, err := f.sync(false)

			assert.Equal(t, "GUEST", readFile(t, filepath.Join(f.guestTree, row.edited)))
			var conflict *ConflictError
			require.ErrorAs(t, err, &conflict)
			require.Len(t, conflict.Conflicts, 1)
			assert.Equal(t, row.edited, conflict.Conflicts[0].Path)
			assert.NotContains(t, err.Error(), "--force does not change this")

			res, err := f.sync(true)

			require.NoError(t, err)
			assert.Equal(t, []string{row.edited}, res.Overridden)
			assert.Equal(t, "NEW", readFile(t, filepath.Join(f.guestTree, row.written)))
		})
	}
}
