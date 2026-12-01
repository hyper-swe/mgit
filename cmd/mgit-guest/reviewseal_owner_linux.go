//go:build linux

package main

import (
	"fmt"
	"os"
	"syscall"
)

// ownedByRootWithGroup reports an error unless path is owned by uid 0 with the
// given group, which is what a seal that held looks like from the outside.
func ownedByRootWithGroup(path string, gid int) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != 0 || int(st.Gid) != gid {
		return fmt.Errorf("%s is not owned by root with group %d", path, gid)
	}
	return nil
}

// stRdonly is ST_RDONLY, the statfs flag for a read-only mount (the Linux ABI value).
const stRdonly = 1

// isReadOnlyMount reports whether path is on a filesystem mounted read-only.
// The mount flag is the kernel's: the host enforces it for a read-only share,
// and a guest cannot clear it without a privilege the seal does not use.
func isReadOnlyMount(path string) bool {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return false
	}
	return st.Flags&stRdonly != 0
}

// isRootOwned reports whether path is owned by uid 0.
func isRootOwned(path string) bool {
	fi, err := os.Lstat(path)
	if err != nil {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Uid == 0
}
