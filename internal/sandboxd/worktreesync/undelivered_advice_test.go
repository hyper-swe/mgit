package worktreesync

import (
	"fmt"
	"io/fs"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// MGIT-186: the refusal named one cause, "the guest's tree is not the one being
// written to", for every way a delivery can fail. It names what each kind of
// mismatch leaves open instead.

// The causes each kind of mismatch leaves open, from the ticket.
var (
	pathCauses = []string{
		"the tree that was written may not be the tree the guest mounts",
		"the guest may have removed or recreated the path during the apply",
	}
	contentCauses = []string{
		"what was staged and what the guest holds may be different kinds of entry, such as a link and a file",
		"the guest may have rewritten the file during the apply",
	}
	modeCauses = []string{"the destination's umask or filesystem may have dropped mode bits"}
)

func TestUndeliveredAdvice_NamesTheCausesEachKindLeavesOpen(t *testing.T) {
	file := Entry{Hash: "aaaa", Mode: 0o644}
	update := Plan{Update: []string{"a.txt"}}
	intended := Manifest{"a.txt": file}
	for name, c := range map[string]struct {
		plan   Plan
		actual Manifest
		causes [][]string
	}{
		"absent":        {update, Manifest{}, [][]string{pathCauses}},
		"still present": {Plan{Delete: []string{"gone.txt"}}, Manifest{"gone.txt": file}, [][]string{pathCauses}},
		"stale content": {update, Manifest{"a.txt": {Hash: "bbbb", Mode: 0o644}}, [][]string{contentCauses}},
		"mode":          {update, Manifest{"a.txt": {Hash: "aaaa", Mode: 0o600}}, [][]string{modeCauses}},
		"two kinds": {
			Plan{Update: []string{"a.txt"}, Delete: []string{"gone.txt"}},
			Manifest{"a.txt": {Hash: "aaaa", Mode: 0o600}, "gone.txt": file},
			[][]string{pathCauses, modeCauses},
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := VerifyDelivery(c.plan, intended, c.actual)
			require.Error(t, err)

			named := map[string]bool{}
			for _, group := range c.causes {
				for _, cause := range group {
					named[cause] = true
				}
			}
			for _, group := range [][]string{pathCauses, contentCauses, modeCauses} {
				for _, cause := range group {
					if named[cause] {
						assert.Contains(t, err.Error(), cause)
					} else {
						assert.NotContains(t, err.Error(), cause, "a kind that did not happen is not advised on")
					}
				}
			}
			assert.NotContains(t, err.Error(), "is not the one being written to")
		})
	}
}

// The case that showed the fault (MGIT-165): a link was staged and a file with
// the target's bytes was read back, in the tree the guest does mount.
func TestUndeliveredAdvice_ALinkReadBackAsAFileNamesADifferentKindOfEntry(t *testing.T) {
	intended := Manifest{"link.txt": {Hash: "hash-of-the-link-target-text", Mode: fs.ModeSymlink | 0o777}}
	actual := Manifest{"link.txt": {Hash: "hash-of-the-file-bytes", Mode: 0o644}}

	err := VerifyDelivery(Plan{Update: []string{"link.txt"}}, intended, actual)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "link.txt (stale content)")
	assert.Contains(t, err.Error(), "different kinds of entry, such as a link and a file")
}

// The message names a few paths and counts the rest. The advice covers every
// path, so a kind found only among the counted ones is still advised on.
func TestUndeliveredAdvice_CoversPathsTheMessageOnlyCounts(t *testing.T) {
	plan := Plan{}
	intended, actual := Manifest{}, Manifest{}
	for i := range maxNamedUndelivered {
		path := fmt.Sprintf("a%02d.txt", i)
		plan.Update = append(plan.Update, path)
		intended[path] = Entry{Hash: "aaaa"}
	}
	plan.Update = append(plan.Update, "z.txt")
	intended["z.txt"] = Entry{Hash: "aaaa"}
	actual["z.txt"] = Entry{Hash: "bbbb"}

	err := VerifyDelivery(plan, intended, actual)

	require.Error(t, err)
	require.NotContains(t, err.Error(), "z.txt", "the stale path is only counted")
	assert.Contains(t, err.Error(), "(and 1 more)")
	for _, cause := range append(append([]string{}, pathCauses...), contentCauses...) {
		assert.Contains(t, err.Error(), cause)
	}
}

// What was verified is still stated, with the way on.
func TestUndeliveredAdvice_KeepsWhatWasVerifiedAndTheNextStep(t *testing.T) {
	err := VerifyDelivery(Plan{Update: []string{"a.txt"}}, Manifest{"a.txt": {Hash: "aaaa"}}, Manifest{})

	require.Error(t, err)
	for _, part := range []string{
		"a.txt (absent)", "Nothing is reported as delivered", "The host worktree is unchanged and safe", "re-run the sync",
	} {
		assert.Contains(t, err.Error(), part)
	}
}
