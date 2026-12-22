package agentadapter

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A begin marker the user typed or left behind must not make the block start
// there: the text after it is theirs. Refs: HSWE-47.8.2
func TestStripMarked_AStrayBeginKeepsTheUsersText(t *testing.T) {
	in := "a\n" + testBegin + "\nmine\n\n" + testBlock + "\n"
	got, found := stripMarked(in, testBegin, testEnd)
	assert.True(t, found)
	assert.Equal(t, "a\n"+testBegin+"\nmine\n", got)
}

func TestReplaceMarked_AStrayBeginKeepsTheUsersText(t *testing.T) {
	in := "a\n" + testBegin + "\nmine\n\n" + testBlock + "\n"
	next := testBegin + "\nnew\n" + testEnd
	assert.Equal(t, "a\n"+testBegin+"\nmine\n\n"+next+"\n", replaceMarked(in, testBegin, testEnd, next))
}

// CLAUDE.md and AGENTS.md are often one file under two names. Taking the block
// out leaves neither a link to nothing nor an empty file. Refs: HSWE-47.8.2
func TestRemoveSandboxBlocks_ASymlinkedPair(t *testing.T) {
	for _, tc := range []struct{ link, target string }{
		{ClaudeMdFile, AgentsMdFile},
		{AgentsMdFile, ClaudeMdFile},
	} {
		t.Run(tc.link+" links to "+tc.target, func(t *testing.T) {
			dir := t.TempDir()
			link, target := filepath.Join(dir, tc.link), filepath.Join(dir, tc.target)
			require.NoError(t, os.WriteFile(target, []byte(testBlock+"\n"), 0o600))
			if err := os.Symlink(tc.target, link); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}

			require.NoError(t, RemoveSandboxBlocks(dir))

			for _, p := range []string{link, target} {
				_, err := os.Lstat(p)
				assert.True(t, os.IsNotExist(err), "%s is left behind", filepath.Base(p))
			}
		})

		t.Run(tc.link+" links to "+tc.target+" with the user's text", func(t *testing.T) {
			dir := t.TempDir()
			link, target := filepath.Join(dir, tc.link), filepath.Join(dir, tc.target)
			require.NoError(t, os.WriteFile(target, []byte("mine\n\n"+testBlock+"\n"), 0o600))
			if err := os.Symlink(tc.target, link); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}

			require.NoError(t, RemoveSandboxBlocks(dir))

			got, err := os.ReadFile(link) //nolint:gosec // a file this test wrote
			require.NoError(t, err, "the link still resolves")
			assert.Equal(t, "mine\n", string(got))
		})
	}
}
