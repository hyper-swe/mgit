//go:build !windows

package agentadapter

import (
	"errors"
	"os"
	"syscall"
)

// nonBlocking lets an open return on a pipe that has no other end.
const nonBlocking = syscall.O_NONBLOCK

// linkCount returns how many names the open file has.
func linkCount(f *os.File) (uint64, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, errors.New("its link count cannot be read")
	}
	return uint64(st.Nlink), nil //nolint:unconvert // the width differs by platform
}
