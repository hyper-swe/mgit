package publish

import "golang.org/x/sys/unix"

// Directory publishes a staging directory without replacing a competing path.
func Directory(stage, dest string) error {
	return unix.RenamexNp(stage, dest, unix.RENAME_EXCL)
}
