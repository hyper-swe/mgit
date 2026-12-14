//go:build linux || darwin

package publish

import (
	"fmt"
	"os"
	"syscall"
)

// Identity identifies the directory across same-filesystem exclusive rename.
func Identity(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() {
		return "", fmt.Errorf("not a directory with stable identity: %s", path)
	}
	return fmt.Sprintf("%d:%d", st.Dev, st.Ino), nil
}
