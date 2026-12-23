package git

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The new pack is safe against a power loss before anything is deleted, and a
// sync that fails stops gc before that. Refs: FR-13.2
func TestGCStore_Repack_SyncsBeforeItDeletes(t *testing.T) {
	from, all := packedAndLoose(t)
	dir := copyStore(t, from)
	f := &faults{}
	gc := gcStoreOn(t, dir, f)
	syncDisk := gc.sync
	gc.sync = func(path string) error {
		_ = f.change("sync " + filepath.Base(path))
		return syncDisk(path)
	}
	require.NoError(t, gc.PackLooseObjects(context.Background(), true))

	var order []string
	for _, name := range f.names {
		kind, what, _ := strings.Cut(name, " ")
		what = filepath.ToSlash(what)
		switch {
		case kind == "sync":
			order = append(order, "sync "+strings.TrimPrefix(filepath.Ext(what), "."))
			if filepath.Ext(what) == "" {
				order[len(order)-1] = name
			}
		case kind == "rename":
			order = append(order, "move "+strings.TrimPrefix(filepath.Ext(what), "."))
		case kind == "remove" && strings.HasPrefix(what, "objects/"):
			order = append(order, "delete")
		}
	}
	require.Greater(t, len(order), 7)
	// go-git gives the pack its name in the stage first.
	assert.Equal(t, []string{"move pack", "sync idx", "sync pack", "move idx", "move pack", "sync pack", "sync objects", "delete"}, order[:8])

	for at := 1; at <= 4; at++ {
		dir := copyStore(t, from)
		before := filesBelow(t, filepath.Join(dir, mgitDirName, "objects"))
		gc, calls := gcStoreOn(t, dir, &faults{}), 0
		gc.sync = func(path string) error {
			if calls++; calls == at {
				return errDisk
			}
			return syncDisk(path)
		}
		require.ErrorIs(t, gc.PackLooseObjects(context.Background(), true), errDisk, "sync %d", at)
		assert.Subset(t, filesBelow(t, filepath.Join(dir, mgitDirName, "objects")), before, "sync %d", at)
		assert.Empty(t, unreadable(dir, all), "sync %d", at)
	}
}

// A second gc replaces the pack of the first and leaves nothing behind.
func TestGCStore_Repack_Twice_LeavesOnePackAndNoStage(t *testing.T) {
	from, all := packedAndLoose(t)
	for range 2 {
		require.NoError(t, gcStoreOn(t, from, &faults{}).PackLooseObjects(context.Background(), true))
		assert.Len(t, filesBelow(t, filepath.Join(from, mgitDirName, "objects", "pack")), 2, "one pack and its index")
		assert.NoDirExists(t, filepath.Join(from, mgitDirName, gcStageDir))
		assert.Empty(t, unreadable(from, all))
	}
}
