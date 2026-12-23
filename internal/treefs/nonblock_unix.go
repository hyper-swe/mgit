//go:build unix

package treefs

import "syscall"

// nonBlock keeps an open from waiting when the entry turns out to be a pipe.
const nonBlock = syscall.O_NONBLOCK
