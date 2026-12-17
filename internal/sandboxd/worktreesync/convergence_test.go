package worktreesync

import (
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
	require.Contains(t, baseline(t, f), "a")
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
