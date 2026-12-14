//go:build !linux && !darwin && !windows

package publish

import "errors"

// Directory refuses when atomic exclusive publication is not supported.
func Directory(stage, dest string) error {
	return errors.New("exclusive directory publication unavailable on this platform")
}

func Identity(path string) (string, error) {
	return "", errors.New("directory identity unavailable on this platform")
}
