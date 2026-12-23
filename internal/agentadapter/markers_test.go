package agentadapter

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testBegin = claudeMdBeginMarker
	testEnd   = claudeMdEndMarker
	testBlock = testBegin + "\nrouted\n" + testEnd
)

// Refs: HSWE-47.8
func TestStripMarked(t *testing.T) {
	cases := []struct {
		name, in, want string
		found          bool
	}{
		{"no block", "mine\n", "mine\n", false},
		{"appended block", "mine\n\n" + testBlock + "\n", "mine\n", true},
		{"block in the middle", "a\n\n" + testBlock + "\nb\n", "a\n\nb\n", true},
		{"two blocks", "a\n\n" + testBlock + "\n\n" + testBlock + "\n", "a\n", true},
		{"only the block", testBlock + "\n", "", true},
		{"stray end marker first", testEnd + "\nmine\n\n" + testBlock + "\n", testEnd + "\nmine\n", true},
		{"begin with no end", "mine\n" + testBegin + "\n", "mine\n" + testBegin + "\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, found := stripMarked(tc.in, testBegin, testEnd)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.found, found)
		})
	}
}

// A symlinked AGENTS.md (often a link to CLAUDE.md) stays a link even when
// its target held only the block. Refs: HSWE-47.8
func TestStripMarkedFile_KeepsASymlink(t *testing.T) {
	dir := t.TempDir()
	target, link := filepath.Join(dir, "target.md"), filepath.Join(dir, AgentsMdFile)
	require.NoError(t, os.WriteFile(target, []byte(testBlock+"\n"), 0o600))
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	require.NoError(t, stripMarkedFile(dir, AgentsMdFile, testBegin, testEnd))

	info, err := os.Lstat(link)
	require.NoError(t, err, "the link is kept")
	assert.NotZero(t, info.Mode()&os.ModeSymlink)
	left, err := os.ReadFile(target) //nolint:gosec // a file this test wrote
	require.NoError(t, err)
	assert.Empty(t, string(left), "the target lost the block")
}

// A worktree that was deleted before its sandbox was removed holds no block, and
// taking the blocks out does not make it again.
func TestRemoveSandboxBlocks_AMissingWorktreeHoldsNone(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	require.NoError(t, RemoveSandboxBlocks(gone))
	assert.NoDirExists(t, gone)
}
