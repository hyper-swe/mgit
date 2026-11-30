package git

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// TestMaterializeDiffs_BadPathStopsEveryChange: one bad path anywhere in the
// list means none of the other changes happens, including the ones listed
// before it. Refs: MGIT-9.2
func TestMaterializeDiffs_BadPathStopsEveryChange(t *testing.T) {
	for _, bad := range []string{"../outside.txt", ".mgit/planted.txt"} {
		t.Run(bad, func(t *testing.T) {
			repo := initTestRepo(t)
			writeAndCommit(t, repo, "MGIT-1", map[string]string{"gone.txt": "kept\n"})
			blob := storeRegularFile(t, repo, "new\n")

			err := repo.MaterializeDiffs([]model.FileDiff{
				{Path: "gone.txt", Operation: model.DiffDeleted},
				{Path: "added.txt", Operation: model.DiffAdded, NewHash: blob.hash.String()},
				{Path: bad, Operation: model.DiffAdded, NewHash: blob.hash.String()},
			})

			require.ErrorContains(t, err, "materialize: invalid path "+bad)
			kept, err := os.ReadFile(filepath.Clean(filepath.Join(repo.Root(), "gone.txt")))
			require.NoError(t, err, "a delete listed before the bad path ran")
			assert.Equal(t, "kept\n", string(kept))
			assert.NoFileExists(t, filepath.Join(repo.Root(), "added.txt"))
		})
	}
}

// TestApplyVerifiedDiff_SaysWhyTheOldStateDoesNotMatch: a missing file and a
// changed file are both content conflicts, and each says which one it is.
// Refs: MGIT-9.2
func TestApplyVerifiedDiff_SaysWhyTheOldStateDoesNotMatch(t *testing.T) {
	repo := initTestRepo(t)
	present := storeRegularFile(t, repo, "present\n")
	older := storeRegularFile(t, repo, "older\n")

	for name, op := range map[string]model.DiffOperation{
		"delete": model.DiffDeleted,
		"modify": model.DiffModified,
	} {
		t.Run(name, func(t *testing.T) {
			diff := model.FileDiff{
				Path: "doc", Operation: op,
				OldHash: older.hash.String(), NewHash: present.hash.String(),
			}

			err := applyVerifiedDiff(map[string]blobEntry{}, diff)
			require.ErrorIs(t, err, model.ErrContentConflict)
			require.ErrorContains(t, err, "doc no longer exists")

			files := map[string]blobEntry{"doc": present}
			err = applyVerifiedDiff(files, diff)
			require.ErrorIs(t, err, model.ErrContentConflict)
			require.ErrorContains(t, err, "doc changed since the diff was computed")
			assert.Equal(t, present, files["doc"], "a refused change left its mark")
		})
	}
}

// TestFastForwardDelivered_BadTargetPathIsNotAHostConflict: a target path
// inside the store directory is refused as a bad path before the host files are
// looked at. It is not reported as a host file to move out of the way, even
// when a file on the host sits where one of its parent directories would go.
// Refs: MGIT-9.2
func TestFastForwardDelivered_BadTargetPathIsNotAHostConflict(t *testing.T) {
	repo := initTestRepo(t)
	blocker := filepath.Join(repo.MgitDir(), "blocker")
	require.NoError(t, os.WriteFile(blocker, []byte("host\n"), 0o600))
	head, err := repo.currentRef()
	require.NoError(t, err)
	files, err := repo.headFiles()
	require.NoError(t, err)
	files[".mgit/blocker/planted.txt"] = storeRegularFile(t, repo, "planted\n")
	target := storeFilesCommit(t, repo, files)

	err = NewMergeStore(repo).FastForwardDelivered(t.Context(), head.Name().Short(), target.String())

	require.ErrorContains(t, err, "path is in an excluded directory")
	var conflict *ProjectionConflictError
	assert.NotErrorAs(t, err, &conflict)
	assert.Equal(t, head.Hash(), branchHash(t, repo, head.Name()), "branch moved")
}
