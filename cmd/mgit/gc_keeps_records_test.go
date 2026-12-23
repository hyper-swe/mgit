package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gitstore "github.com/hyper-swe/mgit/internal/store/git"
)

// lostRecordedCommits returns the commits that the task's records name and
// whose file one.txt the store no longer gives.
func lostRecordedCommits(t *testing.T, root, taskID string, want int) []string {
	t.Helper()
	t.Chdir(root)
	app, err := openAppFromCwd()
	require.NoError(t, err)
	defer app.Close()
	ctx := context.Background()
	records, err := app.Index.GetTaskCommits(ctx, taskID)
	require.NoError(t, err)
	require.Len(t, records, want)
	commits := gitstore.NewCommitStore(app.Repo)
	var lost []string
	for _, r := range records {
		if _, err := commits.GetFileFromCommit(ctx, r.CommitHash, "one.txt"); err != nil {
			lost = append(lost, r.CommitHash+": "+err.Error())
		}
	}
	return lost
}

// Every commit that a record names stays readable after gc, also when the
// branch that led to it has moved or is gone (FR-12).
func TestGC_KeepsEveryRecordedCommit(t *testing.T) {
	const task, branch = "MGIT-82", "task/MGIT-82"
	gc := []string{"gc", "--aggressive"}
	for _, tc := range []struct {
		name    string
		steps   [][]string
		records int
	}{
		{"the task is squashed", [][]string{gc, {"squash", "--task-id", task}, gc}, 3},
		{"the task is squashed twice", [][]string{
			{"squash", "--task-id", task, "-m", "first"},
			gc,
			{"squash", "--task-id", task, "-m", "second"},
			gc,
		}, 4},
		{"the branch is deleted", [][]string{gc, {"branch", "--delete", branch, "--force"}, gc}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := projectWithGit(t)
			wt := filepath.Join(t.TempDir(), "wt")
			require.NoError(t, runCLI(t, "worktree", "add", wt, "--task-id", task))
			t.Chdir(wt)
			for _, name := range []string{"one.txt", "two.txt"} {
				require.NoError(t, os.WriteFile(filepath.Join(wt, name), []byte(name+"\n"), 0o600))
				require.NoError(t, runCLI(t, "commit", "-a", "-m", "add "+name))
			}
			t.Chdir(root)

			for _, step := range tc.steps {
				require.NoError(t, runCLI(t, step...))
			}

			assert.Empty(t, lostRecordedCommits(t, root, task, tc.records), "commits lost by gc")
		})
	}
}

// A recorded commit with a link cannot be packed. gc says so, and does not call
// it missing.
func TestGC_RecordedCommitWithALink_SaysWhyItIsNotPacked(t *testing.T) {
	const task = "MGIT-83"
	root := projectWithGit(t)
	wt := filepath.Join(t.TempDir(), "wt")
	require.NoError(t, runCLI(t, "worktree", "add", wt, "--task-id", task))
	t.Chdir(wt)
	linkTo(t, wt, "lnk", "seed.txt")
	require.NoError(t, runCLI(t, "commit", "-a", "-m", "add a link"))
	t.Chdir(root)
	require.NoError(t, runCLI(t, "branch", "--delete", "task/"+task, "--force"))

	out, err := runCLIOut(t, "gc", "--aggressive")

	require.NoError(t, err)
	assert.Contains(t, out, "1 recorded commits cannot be packed")
	assert.Contains(t, out, "hold a link")
}
