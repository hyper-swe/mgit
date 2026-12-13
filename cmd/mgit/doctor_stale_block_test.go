package main

import (
	"encoding/json"
	"errors"
	"os"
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
	tests := []struct {
		name  string
		block bool
		bound bool
		down  bool
		want  doctor.Status
	}{
		{name: "no_block_needs_no_daemon", down: true, want: doctor.StatusOK},
		{name: "block_with_its_sandbox", block: true, bound: true, want: doctor.StatusOK},
		{name: "block_with_no_sandbox", block: true, want: doctor.StatusDiffers},
		{name: "block_and_no_daemon_answer", block: true, down: true, want: doctor.StatusNotChecked},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wt := doctorRepo(t)
			if tt.block {
				require.NoError(t, agentadapter.UpsertAgentsMd(wt, agentadapter.SandboxEnv{WorktreePath: wt}))
			}
			cwd, err := os.Getwd()
			require.NoError(t, err)
			fc := &fakeSandboxClient{}
			if tt.bound {
				fc.listResult = []model.SandboxInfo{{ID: "01JSB", TaskID: "DOC-1", WorktreePath: cwd}}
			}
			connect := connecting(fc)
			if tt.down {
				connect = unreachable(errors.New("no daemon"))
			}

			row := doctorRow(t, connect, staleBlockRow)

			assert.Equal(t, tt.want, row.Status, "%s %s", row.Summary, row.Reason)
			if tt.want == doctor.StatusDiffers {
				assert.Contains(t, row.Summary, "AGENTS.md", "the file is named")
				assert.NotEmpty(t, row.Remedy)
			}
		})
	}
}
