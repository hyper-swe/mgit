//go:build darwin || linux

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
)

// numberedLines returns "line1\n".."lineN\n" with the given line numbers
// replaced by "EDITn".
func numberedLines(n int, edited ...int) string {
	set := map[int]bool{}
	for _, e := range edited {
		set[e] = true
	}
	var b strings.Builder
	for i := 1; i <= n; i++ {
		if set[i] {
			fmt.Fprintf(&b, "EDIT%d\n", i)
			continue
		}
		fmt.Fprintf(&b, "line%d\n", i)
	}
	return b.String()
}

// A one-line edit prints a hunk with three context lines by default, and
// --unified N sets the context, through the real binary for both `mgit diff`
// and `mgit show`. Refs: HSWE-17.82.3, FR-11
func TestDiffCLI_OneLineEdit_PrintsContextHunk(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	require.True(t, ok)
	cli := filepath.Join(t.TempDir(), "mgit")
	build := exec.CommandContext(t.Context(), "go", "build", "-buildvcs=false", "-o", cli, "./cmd/mgit") //nolint:gosec // G204: fixed build target and test-owned output
	build.Dir = filepath.Clean(filepath.Join(filepath.Dir(source), "..", ".."))
	out, err := build.CombinedOutput()
	require.NoError(t, err, string(out))

	root := t.TempDir()
	file := "notes.txt"
	require.NoError(t, os.WriteFile(filepath.Join(root, file), []byte(numberedLines(30)), 0600))
	liveLandCommand(t, root, cli, "init")
	liveLandCommand(t, root, cli, "work", "wt", "--task-id", "CTX-1")
	native := filepath.Join(root, "wt")
	repo, err := gitstore.OpenLinked(native, filepath.Join(root, ".mgit"), model.TaskBranchName("CTX-1"), time.Now)
	require.NoError(t, err)
	defer func() { require.NoError(t, repo.Close()) }()

	commitState := func(edited ...int) string {
		require.NoError(t, os.WriteFile(filepath.Join(native, file), []byte(numberedLines(30, edited...)), 0600))
		liveLandCommand(t, native, cli, "commit", "-a", "-m", fmt.Sprintf("edit %v", edited))
		head, err := repo.Head()
		require.NoError(t, err)
		return head
	}
	first := commitState(3)
	second := commitState(3, 15)

	tests := []struct {
		name    string
		args    []string
		header  string
		present []string
		absent  []string
	}{
		{
			name:    "diff_default_three",
			args:    []string{"diff", "--from", first, "--to", second},
			header:  "@@ -12,7 +12,7 @@",
			present: []string{" line12\n", " line18\n", "-line15\n", "+EDIT15\n"},
			absent:  []string{" line11\n", " line19\n", " line1\n", " line30\n", "EDIT3"},
		},
		{
			name:    "diff_unified_one",
			args:    []string{"diff", "--from", first, "--to", second, "--unified", "1"},
			header:  "@@ -14,3 +14,3 @@",
			present: []string{" line14\n", " line16\n", "-line15\n", "+EDIT15\n"},
			absent:  []string{" line13\n", " line17\n"},
		},
		{
			name:    "diff_unified_zero",
			args:    []string{"diff", "--from", first, "--to", second, "--unified", "0"},
			header:  "@@ -15 +15 @@",
			present: []string{"-line15\n", "+EDIT15\n"},
			absent:  []string{" line14\n", " line16\n"},
		},
		{
			name:    "show_default_three",
			args:    []string{"show", second},
			header:  "@@ -12,7 +12,7 @@",
			present: []string{" line12\n", " line18\n", "-line15\n", "+EDIT15\n"},
			absent:  []string{" line11\n", " line19\n", " line1\n", " line30\n"},
		},
		{
			name:    "show_unified_one",
			args:    []string{"show", second, "--unified", "1"},
			header:  "@@ -14,3 +14,3 @@",
			present: []string{" line14\n", " line16\n"},
			absent:  []string{" line13\n", " line17\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			shown := liveLandCommand(t, native, cli, tt.args...)
			require.Contains(t, shown, tt.header+"\n", shown)
			require.Equal(t, 1, strings.Count(shown, "\n@@ "), "exactly one hunk\n%s", shown)
			for _, p := range tt.present {
				require.Contains(t, shown, p)
			}
			for _, a := range tt.absent {
				require.NotContains(t, shown, a)
			}
		})
	}

	t.Run("negative_unified_refused", func(t *testing.T) {
		for _, args := range [][]string{
			{"diff", "--from", first, "--to", second, "--unified", "-1"},
			{"show", second, "--unified", "-1"},
		} {
			refusal, err := liveLandCommandResult(t, native, cli, args...)
			require.Error(t, err, refusal)
			require.Contains(t, refusal, "--unified")
		}
	})
}
