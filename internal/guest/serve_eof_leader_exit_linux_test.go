//go:build linux

package guest

import (
	"context"
	"net"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/execwire"
	"github.com/hyper-swe/mgit/internal/model"
)

// TestServe_HostEOFKillsGroupAfterLeaderExited covers the host closing the
// connection after the command itself has exited while a background child in
// its group still holds stdout: the child must be killed and Serve must
// return, as it does while the command is still running.
// Refs: HSWE-17.7.3.2.1
func TestServe_HostEOFKillsGroupAfterLeaderExited(t *testing.T) {
	sup := testSupervisor(t)
	dir := t.TempDir()
	shPid := filepath.Join(dir, "sh.pid")
	bgPid := filepath.Join(dir, "bg.pid")

	client, server := net.Pipe()
	served := make(chan error, 1)
	go func() {
		defer func() { _ = server.Close() }()
		served <- sup.Serve(context.Background(), server)
	}()

	// The shell backgrounds a sleeper that keeps the inherited stdout and
	// stderr, then exits at once.
	script := `sleep 300 & echo $! > "$1"; echo $$ > "$2"`
	require.NoError(t, execwire.WriteRequest(client, model.ExecRequest{
		Command: []string{"/bin/sh", "-c", script, "sh", bgPid, shPid},
	}))

	sh := readPidFile(t, shPid)
	bg := readPidFile(t, bgPid)
	t.Cleanup(func() { _ = syscall.Kill(bg, syscall.SIGKILL) })
	require.Eventually(t, func() bool { return !pidAlive(sh) },
		5*time.Second, 20*time.Millisecond, "the command must have exited before the host goes away")
	// Give the supervisor time to notice the exit: the case under test is a
	// cancel that arrives after that.
	time.Sleep(500 * time.Millisecond)
	require.True(t, pidAlive(bg), "the background child must still be running")

	require.NoError(t, client.Close())

	select {
	case <-served:
	case <-time.After(8 * time.Second): // 2s grace + slack
		t.Fatal("Serve did not return: the command exited before the host went away (HSWE-17.7.3.2.1)")
	}
	require.Eventually(t, func() bool { return !pidAlive(bg) },
		3*time.Second, 50*time.Millisecond, "the background child must be killed after host EOF")
}
