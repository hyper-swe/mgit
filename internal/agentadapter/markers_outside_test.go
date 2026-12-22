package agentadapter

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Block removal changes files of the worktree only: an instruction file that
// resolves outside it is left as it is, and said so. Refs: HSWE-47.8.2
func TestRemoveSandboxBlocks_AFileOutsideTheWorktreeIsLeftAlone(t *testing.T) {
	const text = "mine\n\n" + testBlock + "\n"
	for _, name := range []string{ClaudeMdFile, AgentsMdFile} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			worktree, outside := filepath.Join(base, "wt"), filepath.Join(base, "notes.md")
			require.NoError(t, os.Mkdir(worktree, 0o700))
			require.NoError(t, os.WriteFile(outside, []byte(text), 0o600))
			if err := os.Symlink(filepath.Join("..", "notes.md"), filepath.Join(worktree, name)); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}

			err := RemoveSandboxBlocks(worktree)

			assert.ErrorContains(t, err, "outside the worktree")
			got, rerr := os.ReadFile(outside) //nolint:gosec // a file this test wrote
			require.NoError(t, rerr)
			assert.Equal(t, text, string(got), "a file outside the worktree was changed")
		})
	}
}
