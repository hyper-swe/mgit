//go:build unix

package git

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestStatus_DoesNotWaitOnAPipe: a pipe in the working tree is not project
// content, so it is neither listed nor opened.
func TestStatus_DoesNotWaitOnAPipe(t *testing.T) {
	r := initTestRepo(t)
	writeFile(t, r, "a.txt", "text")
	pipe := filepath.Join(r.Root(), "pipe")
	require.NoError(t, syscall.Mkfifo(pipe, 0o600))
	var files []FileStatus
	done := make(chan error, 1)
	go func() {
		var err error
		files, err = NewWorktreeStore(r).Status(context.Background())
		if _, _, readErr := r.workingFileContent("pipe"); readErr == nil {
			err = os.ErrInvalid
		}
		done <- err
	}()
	select {
	case err := <-done:
		require.NoError(t, err)
		require.Len(t, files, 1)
		assert.Equal(t, "a.txt", files[0].Path)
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
		t.Fatal("the status waited on a pipe")
	}
}

// TestSeedInclude_LeavesAPipeOut: a pattern may cover a pipe; it is not copied.
func TestSeedInclude_LeavesAPipeOut(t *testing.T) {
	r, dest := initTestRepo(t), t.TempDir()
	writeFile(t, r, "gen/a.txt", "text")
	pipe := filepath.Join(r.Root(), "gen", "pipe")
	require.NoError(t, syscall.Mkfifo(pipe, 0o600))
	for _, patterns := range []string{"gen/\n", "gen/?*\n"} {
		require.NoError(t, os.WriteFile(filepath.Join(r.MgitDir(), seedIncludeFileName), []byte(patterns), 0o600))
		done := make(chan error, 1)
		go func() { done <- r.copySeedIncludes(dest) }()
		select {
		case err := <-done:
			require.NoError(t, err)
			requireContent(t, dest, "gen/a.txt", "text")
			assert.NoFileExists(t, filepath.Join(dest, "gen", "pipe"))
		case <-time.After(10 * time.Second):
			if both, err := os.OpenFile(pipe, os.O_RDWR|syscall.O_NONBLOCK, 0); err == nil { //nolint:gosec // a t.TempDir path this test made
				_ = both.Close()
			}
			<-done
			t.Fatal("the copy waited on a pipe")
		}
	}
}
