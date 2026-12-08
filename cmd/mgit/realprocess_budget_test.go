package main

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// MGIT-115, MGIT-184: the tests that run the built binary killed it after a
// fixed 10s. On a loaded host `mgit init` took longer, and the failure read
// "signal: killed", which is what a crash looks like.

const sleeperEnv = "MGIT_TEST_SLEEPER"

// TestRealProcessSleeper is not a test of its own. Run by the tests below as a
// child process, it outlives any budget they give it, or fails at once.
func TestRealProcessSleeper(t *testing.T) {
	switch os.Getenv(sleeperEnv) {
	case "sleep":
		time.Sleep(time.Minute)
	case "fail":
		t.Fatal("the child failed on its own")
	}
}

// runSleeper runs this test binary as the child, through each of the three
// helpers, and returns what each one reports.
func runSleeper(t *testing.T, mode string) map[string]string {
	t.Helper()
	t.Setenv(sleeperEnv, mode)
	self, err := os.Executable()
	require.NoError(t, err)
	dir, only := t.TempDir(), "-test.run=^TestRealProcessSleeper$"

	reports := map[string]string{}
	err = runMgitTest(t, self, dir, only)
	require.Error(t, err)
	reports["runMgitTest"] = err.Error()
	_, err = runMgitTestStdin(t, self, dir, "", only)
	require.Error(t, err)
	reports["runMgitTestStdin"] = err.Error()
	out, code := runMgitTestExit(t, self, dir, only)
	require.NotZero(t, code)
	reports["runMgitTestExit"] = out
	return reports
}

func withBudget(t *testing.T, budget time.Duration) {
	t.Helper()
	saved := realProcessBudget
	realProcessBudget = budget
	t.Cleanup(func() { realProcessBudget = saved })
}

// A run the harness kills says that the harness did it, with its budget and how
// long the run had taken.
func TestRealProcessBudget_AKillSaysTheHarnessDidIt(t *testing.T) {
	withBudget(t, 300*time.Millisecond)

	for helper, report := range runSleeper(t, "sleep") {
		assert.Contains(t, report, "test budget of 300ms exceeded after ", helper)
		assert.Contains(t, report, "the test harness killed the process", helper)
		assert.Contains(t, report, "not a crash", helper)
	}
}

// A process that fails by itself, within its budget, is reported as before.
func TestRealProcessBudget_AFailureWithinTheBudgetIsNotBlamedOnIt(t *testing.T) {
	for helper, report := range runSleeper(t, "fail") {
		// the child prints this file's name, so look for the message itself
		assert.NotContains(t, report, "test budget of", helper)
	}
}

// The budget is far above what these runs take, so a loaded host does not turn
// a passing test red.
func TestRealProcessBudget_LeavesRoomForALoadedHost(t *testing.T) {
	assert.GreaterOrEqual(t, realProcessBudget, 2*time.Minute)
}
