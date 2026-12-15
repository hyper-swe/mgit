//go:build !windows

package agentadapter

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The daemon removes blocks while it tears a sandbox down, so an instruction
// file that is not a regular file must not hold it up. Refs: HSWE-47.8.2
func TestRemoveSandboxBlocks_APipeIsLeftAloneWithoutWaiting(t *testing.T) {
	dir := t.TempDir()
	pipe := filepath.Join(dir, ClaudeMdFile)
	require.NoError(t, syscall.Mkfifo(pipe, 0o600))

	done := make(chan error, 1)
	go func() { done <- RemoveSandboxBlocks(dir) }()

	select {
	case err := <-done:
		assert.ErrorContains(t, err, "not a regular file")
	case <-time.After(5 * time.Second):
		// let the reader go before failing
		if w, err := os.OpenFile(pipe, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil { //nolint:gosec // the test's pipe
			_ = w.Close()
		}
		t.Fatal("block removal waits on a pipe")
	}
}
