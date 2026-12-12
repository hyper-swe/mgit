//go:build unix

package guest

import (
	"os/exec"
	"syscall"
	"time"
)

// setProcessGroup starts cmd in its own process group and makes a context
// cancel stop the whole group: SIGTERM at once, then SIGKILL after
// execKillGrace, which also closes every pipe the group holds so Run returns.
// No WaitDelay is set: it would also cut off an uncancelled exec whose leader
// exits while a background child still writes. It merges with any credential already set
// on cmd.SysProcAttr. The returned sweep func SIGKILLs whatever is left of
// the group; the caller runs it after Run returns for a cancelled exec, so
// a descendant that outlived its leader does not survive. Refs: HSWE-17.7.3.2
func setProcessGroup(cmd *exec.Cmd) (sweep func()) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	var timer *time.Timer
	cmd.Cancel = func() error {
		pgid := cmd.Process.Pid
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		timer = time.AfterFunc(execKillGrace, func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
		return nil
	}
	return func() {
		if timer != nil {
			timer.Stop()
		}
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	}
}
