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

// TestServe_HostEOFKillsTermIgnoringGroup covers the SIGKILL leg: a child
// and descendant that ignore SIGTERM survive the first signal, so the exec
// is only stopped by the SIGKILL after the grace period (or the final
// sweep). Both must be gone, and Serve must have returned, within the grace
// period, the bounded wait and some slack. Refs: HSWE-17.7.3.2
func TestServe_HostEOFKillsTermIgnoringGroup(t *testing.T) {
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

	// An ignored SIGTERM is inherited by the backgrounded sleeper too.
	script := `trap '' TERM; sleep 300 >/dev/null 2>&1 & echo $! > "$1"; echo $$ > "$2"; while :; do sleep 1; done`
	require.NoError(t, execwire.WriteRequest(client, model.ExecRequest{
		Command: []string{"/bin/sh", "-c", script, "sh", bgPid, shPid},
	}))

	sh := readPidFile(t, shPid)
	bg := readPidFile(t, bgPid)
	t.Cleanup(func() {
		_ = syscall.Kill(bg, syscall.SIGKILL)
		_ = syscall.Kill(sh, syscall.SIGKILL)
	})
	require.True(t, pidAlive(sh) && pidAlive(bg), "both processes must be running before the host goes away")

	require.NoError(t, client.Close())

	select {
	case <-served:
	case <-time.After(10 * time.Second): // 2s grace + 3s wait bound + slack
		t.Fatal("Serve did not return after the host closed the connection")
	}
	require.Eventually(t, func() bool { return !pidAlive(sh) && !pidAlive(bg) },
		3*time.Second, 50*time.Millisecond,
		"a SIGTERM-ignoring child and descendant must still be killed after the grace period")
}
