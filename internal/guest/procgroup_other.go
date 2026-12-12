//go:build !unix

package guest

import "os/exec"

// setProcessGroup is a no-op where there are no process groups; the guest
// runs only inside the Linux microVM (FR-17.16). Refs: HSWE-17.7.3.2
func setProcessGroup(_ *exec.Cmd, _ func()) (sweep func()) { return func() {} }
