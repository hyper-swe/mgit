package publish

import "golang.org/x/sys/unix"

// Directory publishes a staging directory without replacing a competing path.
func Directory(stage, dest string) error {
	return unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, dest, unix.RENAME_NOREPLACE)
}
