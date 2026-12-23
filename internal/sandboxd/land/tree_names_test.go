package land

import (
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// TestVerifyTreeBinding_RefusesTwoEntriesWithOneName: a landed tree must be one
// that every disk can hold. Two entries with one name, also when only letter
// case or the Unicode form differs, are refused, and so is a second store.
func TestVerifyTreeBinding_RefusesTwoEntriesWithOneName(t *testing.T) {
	const file, link, dir = filemode.Regular, filemode.Symlink, filemode.Dir
	type entry struct {
		name string
		mode filemode.FileMode
	}
	rows := []struct {
		name    string
		entries []entry // in git's order; a folder holds one file, x
		refused string  // part of the refusal, or "" for a tree that lands
	}{
		{"a_link_and_a_folder", []entry{{"same", link}, {"same", dir}}, "same"},
		{"a_file_and_a_folder", []entry{{"same", file}, {"same", dir}}, "same"},
		{"two_files", []entry{{"same", file}, {"same", file}}, "same"},
		{"a_link_and_a_folder_in_another_case", []entry{{"SAME", link}, {"same", dir}}, "same"},
		{"two_files_in_another_case", []entry{{"README", file}, {"readme", file}}, "readme"},
		{"two_folders_in_another_case", []entry{{"Pkg", dir}, {"pkg", dir}}, "pkg"},
		{"two_unicode_forms", []entry{{"cafe\u0301", file}, {"caf\u00e9", file}}, "caf"},
		{"a_link_and_a_path_below_it_as_one_entry", []entry{{"same", link}, {"same/x", file}}, "same/x"},
		{"a_file_and_a_path_below_it_as_one_entry", []entry{{"same", file}, {"same/x", file}}, "same/x"},
		{"a_path_as_one_entry", []entry{{"other/x", file}}, "other/x"},
		{"the_store_in_another_case", []entry{{".MGIT", dir}}, ".MGIT"},
		{"control_a_link_beside_a_folder", []entry{{"link", link}, {"pkg.go", file}, {"pkg", dir}}, ""},
		{"control_unicode_names", []entry{{"cafe", file}, {"caf\u00e9", file}}, ""},
	}
	for _, row := range rows {
		for _, nested := range []bool{false, true} {
			name := row.name
			if nested {
				name += "_in_a_folder"
			}
			t.Run(name, func(t *testing.T) {
				blob, blobHash := blobObject(t, "text")
				sub, subHash := treeObject(t, []object.TreeEntry{{Name: "x", Mode: file, Hash: plumbing.NewHash(blobHash)}})
				var entries []object.TreeEntry
				var diffs []model.FileDiff
				prefix := ""
				if nested {
					prefix = "top/"
				}
				for _, e := range row.entries {
					hash, path := blobHash, prefix+e.name
					if e.mode == dir {
						hash, path = subHash, path+"/x"
					}
					entries = append(entries, object.TreeEntry{Name: e.name, Mode: e.mode, Hash: plumbing.NewHash(hash)})
					diff := model.FileDiff{Path: path, Operation: model.DiffAdded, NewHash: blobHash}
					// Two files of one name are one path, so a commit claims one change.
					if len(diffs) == 0 || diffs[len(diffs)-1].Path != path {
						diffs = append(diffs, diff)
					}
				}
				tree, treeHash := treeObject(t, entries)
				pool := []Object{blob, sub, tree}
				if nested {
					var top Object
					top, treeHash = treeObject(t, []object.TreeEntry{{Name: "top", Mode: dir, Hash: plumbing.NewHash(treeHash)}})
					pool = append(pool, top)
				}
				commit, c := tbCommit(t, treeHash, "")
				c.FileDiffs = diffs

				err := VerifyTreeBinding(append(pool, commit), c, nil)

				if row.refused == "" {
					require.NoError(t, err)
					return
				}
				require.ErrorIs(t, err, model.ErrLandVerificationFailed)
				assert.Contains(t, err.Error(), row.refused)
			})
		}
	}
}

// TestVerifyTreeBinding_AnOldPairOfNames: a project may already hold two names
// that differ only in letter case or Unicode form. The landing goes through as
// long as it adds nothing to the pair and changes nothing in it.
func TestVerifyTreeBinding_AnOldPairOfNames(t *testing.T) {
	const file, dir = filemode.Regular, filemode.Dir
	oldBlob, oldHash := blobObject(t, "old")
	newBlob, newHash := blobObject(t, "new")
	oldSub, oldSubHash := treeObject(t, []object.TreeEntry{{Name: "x", Mode: file, Hash: plumbing.NewHash(oldHash)}})
	newSub, newSubHash := treeObject(t, []object.TreeEntry{{Name: "x", Mode: file, Hash: plumbing.NewHash(newHash)}})
	parent := map[string]string{"NOTE": oldHash, "Pkg/x": oldHash, "note": oldHash, "other": oldHash, "pkg/x": oldHash}
	rows := []struct {
		name                          string
		upper, upperDir, lower, other string // hashes in the landed tree, "" for gone
		refused                       string
	}{
		{"untouched_lands", oldHash, oldSubHash, oldHash, newHash, ""},
		{"removing_one_of_the_pair_lands", oldHash, oldSubHash, "", newHash, ""},
		{"an_edit_to_one_is_refused", oldHash, oldSubHash, newHash, oldHash, "note"},
		{"an_edit_below_one_is_refused", oldHash, newSubHash, oldHash, oldHash, "Pkg"},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			var entries []object.TreeEntry
			for _, e := range []struct {
				name, hash string
				mode       filemode.FileMode
			}{{"NOTE", row.upper, file}, {"Pkg", row.upperDir, dir}, {"note", row.lower, file}, {"other", row.other, file}, {"pkg", oldSubHash, dir}} {
				if e.hash != "" {
					entries = append(entries, object.TreeEntry{Name: e.name, Mode: e.mode, Hash: plumbing.NewHash(e.hash)})
				}
			}
			tree, treeHash := treeObject(t, entries)
			commit, c := tbCommit(t, treeHash, "")
			landed := map[string]string{"NOTE": row.upper, "note": row.lower, "other": row.other, "pkg/x": oldHash, "Pkg/x": oldHash}
			if row.upperDir == newSubHash {
				landed["Pkg/x"] = newHash
			}
			if row.lower == "" {
				delete(landed, "note")
			}
			c.FileDiffs = diffFileSets(parent, landed)

			err := VerifyTreeBinding([]Object{oldBlob, newBlob, oldSub, newSub, tree, commit}, c, parent)

			if row.refused == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, model.ErrLandVerificationFailed)
			assert.Contains(t, err.Error(), row.refused)
			assert.Contains(t, err.Error(), "letter case")
		})
	}
}

// TestVerifyTreeBinding_RefusesNamesOfTheStoreAndTheRepository: every spelling
// that some disk takes for .git or .mgit is refused on every system.
func TestVerifyTreeBinding_RefusesNamesOfTheStoreAndTheRepository(t *testing.T) {
	for _, name := range []string{".git", ".GIT", "git~1", ".git ", ".git.", ".git::$INDEX_ALLOCATION", ".g\u200cit",
		".mgit", ".MGIT", "MGIT~1", ".mgit ", ".mgit . .", ".mgit:stream", ".m\u200cgit", "\ufeff.mgit"} {
		t.Run(name, func(t *testing.T) {
			blob, hash := blobObject(t, "text")
			sub, subHash := treeObject(t, []object.TreeEntry{{Name: "x", Mode: filemode.Regular, Hash: plumbing.NewHash(hash)}})
			tree, treeHash := treeObject(t, []object.TreeEntry{{Name: name, Mode: filemode.Dir, Hash: plumbing.NewHash(subHash)}})
			commit, c := tbCommit(t, treeHash, "")
			c.FileDiffs = []model.FileDiff{{Path: name + "/x", Operation: model.DiffAdded, NewHash: hash}}

			assert.ErrorIs(t, VerifyTreeBinding([]Object{blob, sub, tree, commit}, c, nil), model.ErrLandVerificationFailed)
		})
	}
	for _, name := range []string{".github", ".gitignore", "mgit", "git", ".mgit-notes", "mgit~1x"} {
		t.Run("control_"+name, func(t *testing.T) {
			blob, hash := blobObject(t, "text")
			tree, treeHash := treeObject(t, []object.TreeEntry{{Name: name, Mode: filemode.Regular, Hash: plumbing.NewHash(hash)}})
			commit, c := tbCommit(t, treeHash, "")
			c.FileDiffs = []model.FileDiff{{Path: name, Operation: model.DiffAdded, NewHash: hash}}

			assert.NoError(t, VerifyTreeBinding([]Object{blob, tree, commit}, c, nil))
		})
	}
}
