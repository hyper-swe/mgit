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
	return copyOwner(path, 0, gid)
}

func copyOwner(path string, uid, gid int) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != uid || int(st.Gid) != gid {
		return fmt.Errorf("%s is not owned by uid %d with group %d", path, uid, gid)
	}
	return nil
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
