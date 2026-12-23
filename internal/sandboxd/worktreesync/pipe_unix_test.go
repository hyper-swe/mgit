//go:build unix

package worktreesync

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makePipe(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, syscall.Mkfifo(path, 0o600))
}

// syncInTime fails the test when the sync waits on the pipe. It then lets
// the waiting sync go, so the test leaves nothing behind.
func syncInTime(t *testing.T, f fixture, pipe string, force bool) (Result, error) {
	t.Helper()
	type outcome struct {
		res Result
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := f.sync(force)
		done <- outcome{res, err}
	}()
	select {
	case out := <-done:
		return out.res, out.err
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
		t.Fatal("the sync waited on a pipe")
		return Result{}, nil
	}
}

// TestSync_APipeDoesNotStopIt: an entry that is no file, link or folder is never
// opened. It is the guest's own entry, or a conflict where the host has the path.
func TestSync_APipeDoesNotStopIt(t *testing.T) {
	t.Run("a_guest_pipe_is_listed_and_kept", func(t *testing.T) {
		f := newFixture(t, map[string]string{"a.txt": "OLD"})
		pipe := filepath.Join(f.guestTree, "run", "pipe")
		makePipe(t, pipe)
		writeTree(t, f.worktree, map[string]string{"a.txt": "NEW"})

		res, err := syncInTime(t, f, pipe, false)

		require.NoError(t, err)
		assert.Equal(t, []string{"a.txt"}, res.Updated)
		assert.Equal(t, []string{"run/pipe"}, res.GuestOnly)
		assert.Equal(t, "NEW", readFile(t, filepath.Join(f.guestTree, "a.txt")))
		info, err := os.Lstat(pipe)
		require.NoError(t, err)
		assert.Equal(t, os.ModeNamedPipe, info.Mode().Type())
	})
	for name, before := range map[string]map[string]string{
		"a_pipe_where_the_host_adds_a_file":   {"b.txt": "B"},
		"a_pipe_where_a_delivered_file_stood": {"a.txt": "OLD", "b.txt": "B"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, before)
			pipe := filepath.Join(f.guestTree, "a.txt")
			if _, delivered := before["a.txt"]; delivered {
				require.NoError(t, os.Remove(pipe))
			}
			makePipe(t, pipe)
			writeTree(t, f.worktree, map[string]string{"a.txt": "NEW", "b.txt": "B2"})

			_, err := syncInTime(t, f, pipe, false)

			require.ErrorIs(t, err, ErrConflict)
			assert.Contains(t, err.Error(), "a.txt")
			assert.Equal(t, "B", readFile(t, filepath.Join(f.guestTree, "b.txt")), "nothing is written")

			res, err := syncInTime(t, f, pipe, true)

			require.NoError(t, err)
			assert.Equal(t, []string{"a.txt"}, res.Overridden)
			assert.Equal(t, "NEW", readFile(t, pipe))
		})
	}
	t.Run("a_pipe_is_not_an_empty_file", func(t *testing.T) {
		f := newFixture(t, map[string]string{"b.txt": "B"})
		pipe := filepath.Join(f.guestTree, "a.txt")
		makePipe(t, pipe)
		writeTree(t, f.worktree, map[string]string{"a.txt": ""})

		_, err := syncInTime(t, f, pipe, false)

		require.ErrorIs(t, err, ErrConflict)
		assert.Contains(t, err.Error(), "a.txt")
		listing, err := BuildManifest(f.guestTree)
		require.NoError(t, err)
		assert.Equal(t, os.ModeNamedPipe, listing["a.txt"].Mode.Type())
		assert.Empty(t, listing["a.txt"].Hash)
	})
	t.Run("a_pipe_in_the_host_worktree_is_not_delivered", func(t *testing.T) {
		f := newFixture(t, map[string]string{"a.txt": "OLD"})
		pipe := filepath.Join(f.worktree, "pipe")
		makePipe(t, pipe)
		writeTree(t, f.worktree, map[string]string{"a.txt": "NEW"})

		res, err := syncInTime(t, f, pipe, false)

		require.NoError(t, err)
		assert.Equal(t, []string{"a.txt"}, res.Updated)
		_, err = os.Lstat(filepath.Join(f.guestTree, "pipe"))
		assert.ErrorIs(t, err, os.ErrNotExist)
	})
}
