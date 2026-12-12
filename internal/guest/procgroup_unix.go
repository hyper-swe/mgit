//go:build unix

package guest

import (
	"os/exec"
	"syscall"
	"time"
)

// setProcessGroup starts cmd in its own process group and makes a context
// cancel stop the whole group: SIGTERM at once, then SIGKILL after
// execKillGrace, which also closes every pipe the group holds. A descendant
// that left the group (setsid) is out of reach of both, so execPipeBound after
// the cancel closeOutput ends the wait on its pipes. Nothing is bounded unless
// the exec is cancelled: a command that exits while a background child still
// writes keeps streaming. It merges with any credential already set on
// cmd.SysProcAttr. The returned sweep func stops the timers and SIGKILLs
// whatever is left of the group; the caller runs it after the command has been
// waited for when the exec was cancelled, so a descendant that outlived its
// leader does not survive. Refs: HSWE-17.7.3.2, HSWE-17.7.3.2.1
func setProcessGroup(cmd *exec.Cmd, closeOutput func()) (sweep func()) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	var timer, bound *time.Timer
	cmd.Cancel = func() error {
		pgid := cmd.Process.Pid
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		timer = time.AfterFunc(execKillGrace, func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
		bound = time.AfterFunc(execPipeBound, closeOutput)
		return nil
	}
	return func() {
		if timer != nil {
			timer.Stop()
		}
		if bound != nil {
			bound.Stop()
		}
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	}
}
