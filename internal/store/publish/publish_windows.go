package publish

import "golang.org/x/sys/windows"

// Directory publishes a staging directory without replacement or cross-volume copy.
func Directory(stage, dest string) error {
	from, err := windows.UTF16PtrFromString(stage)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(dest)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, 0)
}
