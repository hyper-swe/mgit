package worktreesync

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func baseline(t *testing.T, f fixture) Manifest {
	t.Helper()
	m, err := LoadManifest(f.stateDir)
	require.NoError(t, err)
	return m
}

func TestSyncEqualCreateAndEdit(t *testing.T) {
	for _, mode := range []os.FileMode{0644, 0755} {
		t.Run(mode.String(), func(t *testing.T) {
			f := newFixture(t, map[string]string{"edit": "before"})
			for _, path := range []string{"new", "edit"} {
				for _, root := range []string{f.worktree, f.guestTree} {
					writeTree(t, root, map[string]string{path: "same"})
					perm := mode
					if root == f.worktree {
						perm &= 0700
					}
					require.NoError(t, os.Chmod(filepath.Join(root, path), perm)) //nolint:gosec // fixture permissions
				}
			}
			before := baseline(t, f)
			_, err := Sync(Request{WorktreePath: f.worktree, PrivateStorePath: f.store, StateDir: f.stateDir, GuestTree: f.guestTree, DryRun: true})
			require.NoError(t, err)
			require.Equal(t, before, baseline(t, f))
			res, err := f.sync(false)
			require.NoError(t, err)
			require.False(t, res.Changed())
			got := baseline(t, f)
			for _, path := range []string{"new", "edit"} {
				require.NotEmpty(t, got[path].Hash)
				require.NotEqual(t, before[path].Hash, got[path].Hash)
				info, err := os.Stat(filepath.Join(f.guestTree, path))
				require.NoError(t, err)
				require.Equal(t, mode, info.Mode().Perm())
			}
			writeTree(t, f.worktree, map[string]string{"new": "later"})
			_, err = f.sync(false)
			require.NoError(t, err)
			require.Equal(t, "later", readFile(t, filepath.Join(f.guestTree, "new")))
		})
	}
}

func TestSyncMutualDeletionThenGuestRecreation(t *testing.T) {
	f := newFixture(t, map[string]string{"a": "old"})
	for _, root := range []string{f.worktree, f.guestTree} {
		require.NoError(t, os.Remove(filepath.Join(root, "a")))
	}
	_, err := f.sync(false)
	require.NoError(t, err)
	require.NotContains(t, baseline(t, f), "a")
	writeTree(t, f.guestTree, map[string]string{"a": "old"})
	_, err = f.sync(false)
	require.NoError(t, err)
	require.Equal(t, "old", readFile(t, filepath.Join(f.guestTree, "a")))
}

func TestSyncGuestRewriteDuringReconcile(t *testing.T) {
	f := newFixture(t, nil)
	for _, root := range []string{f.worktree, f.guestTree} {
		writeTree(t, root, map[string]string{"a": "shared"})
	}
	writeTree(t, f.worktree, map[string]string{"b": "update"})
	orig := applyPlan
	t.Cleanup(func() { applyPlan = orig })
	applyPlan = func(src, dst string, p Plan) error {
		writeTree(t, dst, map[string]string{"a": "later"})
		return orig(src, dst, p)
	}
	_, err := f.sync(false)
	require.NoError(t, err)
	require.Equal(t, fmt.Sprintf("%x", sha256.Sum256([]byte("shared"))), baseline(t, f)["a"].Hash)
	require.Equal(t, "later", readFile(t, filepath.Join(f.guestTree, "a")))
}

func TestSyncEqualLinksAndMixedConflict(t *testing.T) {
	f := newFixture(t, map[string]string{"target": "ok", "other": "ok"})
	for _, root := range []string{f.worktree, f.guestTree} {
		require.NoError(t, os.Symlink("target", filepath.Join(root, "link")))
	}
	before := baseline(t, f)
	writeTree(t, f.worktree, map[string]string{"other": "host"})
	writeTree(t, f.guestTree, map[string]string{"other": "guest"})
	_, err := f.sync(false)
	require.ErrorIs(t, err, ErrConflict)
	require.ErrorContains(t, err, "other")
	require.NotContains(t, err.Error(), "link")
	require.Equal(t, before, baseline(t, f))
	writeTree(t, f.worktree, map[string]string{"other": "guest"})
	res, err := f.sync(false)
	require.NoError(t, err)
	require.False(t, res.Changed())
	require.Contains(t, baseline(t, f), "link")
}

func TestComputeLandingModesAndConflicts(t *testing.T) {
	base := Entry{Hash: "old", Mode: 0644}
	host := Entry{Hash: "new", Mode: 0600}
	edited := Entry{Hash: "guest", Mode: 0644}
	link := Entry{Hash: "new", Mode: os.ModeSymlink | 0777}
	for _, tc := range []struct {
		name             string
		h, g             Entry
		conflict, update bool
	}{
		{"dirty guest beside unrelated landing", Entry{Hash: "old", Mode: 0600}, edited, false, false},
		{"owner execute", host, Entry{Hash: "new", Mode: 0700}, true, false},
		{"different type", host, link, true, false},
		{"different targets", link, Entry{Hash: "other", Mode: link.Mode}, true, false},
		{"host deletion", Entry{}, edited, true, false},
		{"guest deletion", host, Entry{}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, g := Manifest{}, Manifest{}
			if tc.h.Hash != "" {
				h["a"] = tc.h
			}
			if tc.g.Hash != "" {
				g["a"] = tc.g
			}
			p := Compute(Manifest{"a": base}, h, g)
			require.Equal(t, tc.conflict, p.Blocked())
			require.Equal(t, tc.update, len(p.Update) > 0)
			require.Empty(t, p.Delete)
		})
	}
}

func TestSyncHeal076Record(t *testing.T) {
	f := newFixture(t, map[string]string{"edit": "old"})
	// The original on-disk record: SHA-256 of "old" and mode 0600.
	const previous = `{"edit":{"Hash":"cba06b5736faf67e54b07b561eae94395e774c517a7d910a54369e1263ccfbd4","Mode":384}}`
	require.NoError(t, os.WriteFile(filepath.Join(f.stateDir, manifestName), []byte(previous), 0600))
	reserved := map[string]string{".git/HEAD": "guest git", ".mgit/HEAD": "guest store"}
	writeTree(t, f.guestTree, reserved)
	writeTree(t, f.worktree, map[string]string{".git/HEAD": "host git"})
	files := map[string]string{"edit": "changed", "added": "new"}
	for _, root := range []string{f.worktree, f.guestTree} {
		writeTree(t, root, files)
	}
	expected, err := BuildManifest(f.guestTree)
	require.NoError(t, err)
	result, err := f.sync(false)
	require.NoError(t, err)
	require.False(t, result.Changed())
	got := baseline(t, f)
	for path := range files {
		require.Equal(t, expected[path], got[path])
	}
	for path, want := range reserved {
		require.NotContains(t, got, path)
		require.Equal(t, want, readFile(t, filepath.Join(f.guestTree, path)))
	}
}

func TestSyncNamedDivergenceAndRemedy(t *testing.T) {
	f := newFixture(t, map[string]string{"a": "first", "b": "second", "removed": "before"})
	writeTree(t, f.worktree, map[string]string{"mode": "same", "kind": "symlink:a"})
	writeTree(t, f.guestTree, map[string]string{"mode": "same", "removed": "draft"})
	require.NoError(t, os.Chmod(filepath.Join(f.guestTree, "mode"), 0700)) //nolint:gosec // test owner execute
	require.NoError(t, os.Remove(filepath.Join(f.worktree, "removed")))
	require.NoError(t, os.Symlink("a", filepath.Join(f.guestTree, "kind")))
	require.NoError(t, os.Symlink("a", filepath.Join(f.worktree, "target")))
	require.NoError(t, os.Symlink("b", filepath.Join(f.guestTree, "target")))
	before := baseline(t, f)
	guest, err := BuildManifest(f.guestTree)
	require.NoError(t, err)
	_, err = f.sync(false)
	require.ErrorIs(t, err, ErrConflict)
	var conflict *ConflictError
	require.ErrorAs(t, err, &conflict)
	paths := make([]string, 0, len(conflict.Conflicts))
	for _, c := range conflict.Conflicts {
		paths = append(paths, c.Path)
		require.ErrorContains(t, err, c.Path)
	}
	require.ElementsMatch(t, []string{"mode", "kind", "target", "removed"}, paths)
	require.Equal(t, before, baseline(t, f))
	after, readErr := BuildManifest(f.guestTree)
	require.NoError(t, readErr)
	require.Equal(t, guest, after)
	require.ErrorContains(t, err, "Save the guest copy with mgit sandbox export --task-id <id> <guest-path> <host-path> before resolving differences.")
	require.ErrorContains(t, err, "Only to discard conflicting guest changes, use mgit sandbox sync --task-id <id> --force. It replaces or deletes those paths and reports each one.")
}
