package agentadapter

import (
	"os"
	"syscall"
)

// nonBlocking is not needed here: a worktree file is never a waiting pipe.
const nonBlocking = 0

// linkCount returns how many names the open file has.
func linkCount(f *os.File) (uint64, error) {
	var d syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &d); err != nil {
		return 0, err
	}
	return uint64(d.NumberOfLinks), nil
}
