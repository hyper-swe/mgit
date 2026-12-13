package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/agentadapter"
	"github.com/hyper-swe/mgit/internal/doctor"
	"github.com/hyper-swe/mgit/internal/model"
)

const staleBlockRow = "worktree/sandbox-block"

// doctorRow runs `mgit doctor --json` and returns the named row.
func doctorRow(t *testing.T, connect connectFunc, name string) doctor.Result {
	t.Helper()
	// Other rows may fail against a fake daemon, so the exit code is not the point.
	out, _ := runDoctor(t, connect, "--json")
	var report struct {
		Checks []doctor.Result `json:"checks"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &report), "raw: %s", out)
	for _, c := range report.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("doctor has no %s row: %s", name, out)
	return doctor.Result{}
}

// TestDoctor_SandboxBlockWithoutASandbox: a generated block in a worktree
// tells an agent its shell runs in a microVM, so doctor says when no sandbox
// is bound there. Refs: HSWE-47.8.1
func TestDoctor_SandboxBlockWithoutASandbox(t *testing.T) {
	const unterminated = "<!-- BEGIN mgit-sandbox (generated; do not edit) -->\nrouted into a microVM\n"
	tests := []struct {
		name  string
		file  string // where the block is written; "" for no block
		root  bool   // in the main repository, not the recorded worktree
		text  string // written as is, in place of the generated block
		bound bool
		down  bool
		want  doctor.Status
	}{
		{name: "no_block_needs_no_daemon", down: true, want: doctor.StatusOK},
		{name: "worktree_block_with_its_sandbox", file: agentadapter.AgentsMdFile, bound: true, want: doctor.StatusOK},
		{name: "worktree_block_with_no_sandbox", file: agentadapter.AgentsMdFile, want: doctor.StatusDiffers},
		{name: "claude_md_block_with_no_sandbox", file: agentadapter.ClaudeMdFile, want: doctor.StatusDiffers},
		{name: "main_repository_block_with_no_sandbox", file: agentadapter.AgentsMdFile, root: true, want: doctor.StatusDiffers},
		{name: "block_with_no_end_marker", file: agentadapter.AgentsMdFile, text: unterminated, want: doctor.StatusDiffers},
		{name: "block_and_no_daemon_answer", file: agentadapter.AgentsMdFile, down: true, want: doctor.StatusNotChecked},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doctorRepo(t)
			wt, err := os.Getwd()
			require.NoError(t, err)
			root, err := sandboxRepoRoot(wt)
			require.NoError(t, err)
			// The premise: doctor runs in a linked worktree, so a block there is
			// found only through the recorded worktrees.
			require.NotEqual(t, samePath(root), samePath(wt))

			dir := wt
			if tt.root {
				dir = root
			}
			path := filepath.Join(dir, tt.file)
			switch {
			case tt.text != "":
				require.NoError(t, os.WriteFile(path, []byte(tt.text), 0o600))
			case tt.file == agentadapter.ClaudeMdFile:
				require.NoError(t, agentadapter.UpsertClaudeMd(dir, agentadapter.SandboxEnv{WorktreePath: dir}))
			case tt.file != "":
				require.NoError(t, agentadapter.UpsertAgentsMd(dir, agentadapter.SandboxEnv{WorktreePath: dir}))
			}

			fc := &fakeSandboxClient{}
			if tt.bound {
				fc.listResult = []model.SandboxInfo{{ID: "01JSB", TaskID: "DOC-1", WorktreePath: dir}}
			}
			connect := connecting(fc)
			if tt.down {
				connect = unreachable(errors.New("no daemon"))
			}

			row := doctorRow(t, connect, staleBlockRow)

			assert.Equal(t, tt.want, row.Status, "%s %s", row.Summary, row.Reason)
			if tt.want == doctor.StatusDiffers {
				assert.Contains(t, row.Summary, tt.file, "the file is named")
				assert.NotEmpty(t, row.Remedy)
			}
		})
	}
}
