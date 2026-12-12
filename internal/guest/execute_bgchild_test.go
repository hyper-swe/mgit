package guest

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/hyper-swe/mgit/internal/model"
)

// TestExecute_LeaderExitsWhileBackgroundChildHoldsStdout pins the
// behaviour of an exec that is NOT cancelled: when the leader exits while a
// background child still holds stdout, Execute keeps streaming until that
// child closes the pipe and reports no error, exactly as it did before the
// guest started watching for host EOF. A bounded pipe wait must apply only
// to a cancelled exec. Refs: HSWE-17.7.3.2
func TestExecute_LeaderExitsWhileBackgroundChildHoldsStdout(t *testing.T) {
	skipWithoutPOSIXShell(t)
	sup := testSupervisor(t)

	// The subshell outlives the leader by 4s, longer than the cancel-path
	// wait bound (3s), so a wait bound set on every exec would cut it off.
	stdout, _, outcome := run(t, sup, model.ExecRequest{
		Command: []string{"/bin/sh", "-c", "(sleep 4; echo late) & echo early"},
	})

	assert.Zero(t, outcome.ExitCode)
	assert.Equal(t, "early\nlate\n", stdout, "output written after the leader exited must still stream")
}
