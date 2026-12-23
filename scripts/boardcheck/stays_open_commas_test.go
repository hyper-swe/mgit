package main

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// MGIT-265: the workflow joined a commit's Stays-Open trailers with a comma
// and the tool split on commas, so a reason was cut at its first one and the
// fragment was reported as the whole reason.

// workflowLogFormat is the --format the board-drift workflow runs.
func workflowLogFormat(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../../.github/workflows/board-drift.yml")
	require.NoError(t, err)
	match := regexp.MustCompile(`--format='([^']+)'`).FindStringSubmatch(string(raw))
	require.Len(t, match, 2, "the workflow's git log format")
	return match[1]
}

// This runs git with the workflow's own format over a commit with two
// Stays-Open trailers, so the two sides of the pipe are checked together.
func TestStaysOpen_ReasonsWithCommasArriveWholeThroughTheWorkflowsLog(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed: the workflow's log format was not run")
	}
	const first = "took effect, as its acceptance asks; the rest, later"
	const second = "(symbol missing, --version failing) is a later delivery"
	repo := t.TempDir()
	run := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // G204: fixed arguments in a test-owned repository
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@localhost",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@localhost")
		out, err := cmd.Output()
		require.NoError(t, err, "git %s", strings.Join(args, " "))
		return string(out)
	}
	run("init", "--quiet")
	run("commit", "--quiet", "--allow-empty", "-m", "feat: two that stay open\n\n"+
		"Refs: MGIT-1, MGIT-2\nStays-Open: MGIT-1 — "+first+"\nStays-Open: MGIT-2 — "+second)

	commits := parseLog(strings.NewReader(run("log", "--no-merges", "--format="+workflowLogFormat(t))))

	require.Len(t, commits, 1)
	assert.Equal(t, map[string]string{"MGIT-1": first, "MGIT-2": second}, commits[0].staysOpen)
	assert.Equal(t, []string{"MGIT-1", "MGIT-2"}, commits[0].refs)
	rows, _, open := judge(commits, map[string]string{"MGIT-1": "open", "MGIT-2": "open"})
	assert.Empty(t, open, "both are acknowledged")
	report := strings.Join(rows, "\n")
	assert.Contains(t, report, first)
	assert.Contains(t, report, second)
}
