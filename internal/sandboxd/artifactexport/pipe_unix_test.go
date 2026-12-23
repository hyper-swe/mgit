//go:build unix

package artifactexport

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestCopyRegular_DoesNotWaitOnAPipe: a planned file that is a pipe by the time
// it is copied is refused.
func TestCopyRegular_DoesNotWaitOnAPipe(t *testing.T) {
	pipe := filepath.Join(t.TempDir(), "pipe")
	requireFIFO(t, pipe)
	done := make(chan error, 1)
	go func() {
		_, _, err := copyRegular(pipe, filepath.Join(filepath.Dir(pipe), "out"), 0o600, 100)
		done <- err
	}()
	select {
	case err := <-done:
		require.ErrorIs(t, err, ErrUnsafePath)
	case <-time.After(10 * time.Second):
		// Opening both ends lets a waiting open go; there may be several.
		for waiting := true; waiting; {
			if both, err := os.OpenFile(pipe, os.O_RDWR|syscall.O_NONBLOCK, 0); err == nil { //nolint:gosec // a t.TempDir path this test made
				_ = both.Close()
			}
			select {
			case <-done:
				waiting = false
			case <-time.After(50 * time.Millisecond):
			}
		}
		t.Fatal("the export waited on a pipe")
	}
}
