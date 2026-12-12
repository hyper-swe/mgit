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

// TestServe_HostEOFReturnsWithSetsidDescendantHoldingPipe is the red test for
// HSWE-17.7.3.2.1 and is expected to FAIL until that ticket is fixed: after
// host EOF a descendant that left the process group (setsid) while holding
// stdout keeps the output pipe open, so Execute's Run never returns and Serve
// hangs. The group kill cannot reach it, and a wait bound set on every exec is
// not an option (it would cut off uncancelled execs; see
// TestExecute_LeaderExitsWhileBackgroundChildHoldsStdout). The fix needs owned
// pipes or a wait that is bounded only after the cancel fired.
func TestServe_HostEOFReturnsWithSetsidDescendantHoldingPipe(t *testing.T) {
	sup := testSupervisor(t)
	dir := t.TempDir()
	escPid := filepath.Join(dir, "esc.pid")

	client, server := net.Pipe()
	served := make(chan error, 1)
	go func() {
		defer func() { _ = server.Close() }()
		served <- sup.Serve(context.Background(), server)
	}()

	// The descendant starts its own session (outside the exec's group) and
	// keeps the inherited stdout/stderr open; the leader waits on it.
	script := `setsid sh -c 'echo $$ > "$1"; exec sleep 300' sh "$1" & wait`
	require.NoError(t, execwire.WriteRequest(client, model.ExecRequest{
		Command: []string{"/bin/sh", "-c", script, "sh", escPid},
	}))

	esc := readPidFile(t, escPid)
	t.Cleanup(func() { _ = syscall.Kill(esc, syscall.SIGKILL) })
	require.True(t, pidAlive(esc), "the escaped descendant must be running before the host goes away")

	require.NoError(t, client.Close()) // host EOF mid-Execute

	select {
	case <-served:
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return: a setsid descendant still holds the output pipe (HSWE-17.7.3.2.1)")
	}
}
