package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/agentadapter"
	"github.com/hyper-swe/mgit/internal/model"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
)

// linkTo makes name in dir a link to target.
func linkTo(t *testing.T, dir, name, target string) {
	t.Helper()
	if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
		t.Skipf("links unavailable: %v", err)
	}
}

// TestInit_WritesNothingOutsideTheProject: a project can hold a link where init
// writes a file. The link's target outside the project stays as it is, the
// project is initialized, and the other files are written.
func TestInit_WritesNothingOutsideTheProject(t *testing.T) {
	for _, name := range agentFiles {
		t.Run(name, func(t *testing.T) {
			dir, outside := t.TempDir(), t.TempDir()
			write(t, outside, "file", "mine\n")
			linkTo(t, dir, name, filepath.Join(outside, "file"))

			initAt(t, dir)

			assert.Equal(t, "mine\n", read(t, outside, "file"))
			assert.True(t, has(dir, ".mgit"), "the project is initialized")
			for _, other := range agentFiles {
				assert.True(t, has(dir, other), "%s is there", other)
			}
		})
	}
}

// TestInit_KeepsALinkBetweenTheInstructionFiles: CLAUDE.md linked to AGENTS.md
// inside the project works as before.
func TestInit_KeepsALinkBetweenTheInstructionFiles(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "AGENTS.md", "mine\n")
	linkTo(t, dir, "CLAUDE.md", "AGENTS.md")

	initAt(t, dir)

	assert.Equal(t, "mine\n@MGIT.md\n"+agentsSentence+"\n", read(t, dir, "AGENTS.md"))
	info, err := os.Lstat(filepath.Join(dir, "CLAUDE.md"))
	require.NoError(t, err)
	assert.NotZero(t, info.Mode()&os.ModeSymlink, "the link is kept")
}

// TestInit_TheTakeBackWritesNothingOutsideTheProject: a failed init puts its own
// files back. A file outside the project was never init's to write, so what
// somebody else wrote there meanwhile stays.
func TestInit_TheTakeBackWritesNothingOutsideTheProject(t *testing.T) {
	for _, name := range agentFiles {
		t.Run(name, func(t *testing.T) {
			dir, outside := t.TempDir(), t.TempDir()
			write(t, outside, "file", "mine\n")
			linkTo(t, dir, name, filepath.Join(outside, "file"))

			undo := snapshotAgentFiles(dir)
			write(t, outside, "file", "mine, edited meanwhile\n")
			undo()

			assert.Equal(t, "mine, edited meanwhile\n", read(t, outside, "file"))
		})
	}
}

// TestWorkSetup_SaysWhenRoutingWasNotWritten: when CLAUDE.md or an agent's
// folder is a link out of the worktree, nothing is written there, and the output
// does not claim that the routing is in place.
func TestWorkSetup_SaysWhenRoutingWasNotWritten(t *testing.T) {
	for _, name := range []string{"CLAUDE.md", ".claude", ".codex", ".cursor"} {
		t.Run(name, func(t *testing.T) {
			path, outside := t.TempDir(), t.TempDir()
			target := outside
			if name == "CLAUDE.md" {
				target = filepath.Join(outside, "file")
			}
			linkTo(t, path, name, target)

			out, _, err := runWorkSetup(t, &fakeWorktreeAdder{},
				workOptions{Path: path, TaskID: "MGIT-7.2", LaunchSandbox: true}, nil)

			require.NoError(t, err)
			left, err := os.ReadDir(outside)
			require.NoError(t, err)
			assert.Empty(t, left, "nothing is written outside the worktree")
			assert.Contains(t, out, "warning:")
			assert.Contains(t, out, name, "the warning names the file")
			assert.NotContains(t, out, "Wired agent routing")
		})
	}
}

// TestWorkSetup_ClaimsNoTierForWiringThatWasNotWritten: the routing tiers hold
// only for hooks that are in place. When one was not written, the output gives no
// tier and says why.
func TestWorkSetup_ClaimsNoTierForWiringThatWasNotWritten(t *testing.T) {
	for _, agent := range []string{"claude", "codex", "cursor"} {
		t.Run(agent, func(t *testing.T) {
			_, known := agentadapter.LookupFamily(agent)
			require.True(t, known)
			path, outside := t.TempDir(), t.TempDir()
			linkTo(t, path, "."+agent, outside)

			out, _, err := runWorkSetup(t, &fakeWorktreeAdder{},
				workOptions{Path: path, TaskID: "MGIT-7.2", LaunchSandbox: true, Agent: agent}, nil)

			require.NoError(t, err)
			assert.NotContains(t, out, "ENFORCED")
			assert.NotContains(t, out, "Routing: "+agent+"=")
			assert.Contains(t, out, "Command routing: INCOMPLETE")
		})
	}
}

// TestWriteSandboxEnvDoc_OneRefusalLeavesTheOther: when one of the two
// instruction files is a link out of the worktree, the other still gets the
// sandbox's network mode, and only that one is recorded as mgit's own.
func TestWriteSandboxEnvDoc_OneRefusalLeavesTheOther(t *testing.T) {
	for refused, other := range map[string]string{"CLAUDE.md": "AGENTS.md", "AGENTS.md": "CLAUDE.md"} {
		t.Run(refused, func(t *testing.T) {
			wt, outside := t.TempDir(), t.TempDir()
			write(t, outside, "file", "mine\n")
			linkTo(t, wt, refused, filepath.Join(outside, "file"))
			write(t, wt, other, "mine\n")

			var warn bytes.Buffer
			writeSandboxEnvDoc(&warn, &model.SandboxInfo{
				WorktreePath: wt, NetworkMode: model.NetworkModeAllowlist, NetworkAllowlist: []string{"github.com"},
			}, "mgit work")

			assert.Equal(t, "mine\n", read(t, outside, "file"))
			assert.Contains(t, warn.String(), "could not update "+refused)
			assert.Contains(t, read(t, wt, other), "github.com", "the other file has the network mode")
			recorded, err := gitstore.ReadGeneratedPaths(wt)
			require.NoError(t, err)
			assert.Equal(t, []string{other}, recorded, "only the written file is mgit's own")
		})
	}
}
