//go:build linux

package guest

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/execwire"
	"github.com/hyper-swe/mgit/internal/model"
)

// pidAlive reports whether pid is a live (non-zombie) process, read from
// /proc so a reaped-late zombie does not count as alive.
func pidAlive(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	s := string(b)
	i := strings.LastIndex(s, ")")
	if i < 0 || i+2 >= len(s) {
		return false
	}
	return s[i+2] != 'Z'
}

func readPidFile(t *testing.T, path string) int {
	t.Helper()
	var pid int
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(path) //nolint:gosec // test temp file
		if err != nil {
			return false
		}
		n, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil {
			return false
		}
		pid = n
		return true
	}, 5*time.Second, 20*time.Millisecond, "the child never wrote %s", path)
	return pid
}

// TestServe_HostEOFKillsProcessGroup is the red test for HSWE-17.7.3.2:
// when the host closes the exec connection mid-run, Serve returns and the
// child AND its descendant are gone within the grace period plus slack. A
// silent child that holds no pipe to the host is the case the host
// transport close cannot reach today. Refs: HSWE-17.7.3.2
func TestServe_HostEOFKillsProcessGroup(t *testing.T) {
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

	// The shell backgrounds a sleeper (stdout/stderr redirected away, so it
	// holds no pipe to the host) and waits on it; both would run 5 minutes.
	script := `sleep 300 >/dev/null 2>&1 & echo $! > "$1"; echo $$ > "$2"; wait`
	require.NoError(t, execwire.WriteRequest(client, model.ExecRequest{
		Command: []string{"/bin/sh", "-c", script, "sh", bgPid, shPid},
	}))

	sh := readPidFile(t, shPid)
	bg := readPidFile(t, bgPid)
	// Whatever happens below, never leave a 5-minute sleeper behind.
	t.Cleanup(func() {
		_ = syscall.Kill(bg, syscall.SIGKILL)
		_ = syscall.Kill(sh, syscall.SIGKILL)
	})
	require.True(t, pidAlive(sh) && pidAlive(bg), "both processes must be running before the host goes away")

	require.NoError(t, client.Close()) // host EOF mid-Execute

	select {
	case <-served:
	case <-time.After(8 * time.Second): // 2s grace + slack
		t.Fatal("Serve did not return after the host closed the connection")
	}
	require.Eventually(t, func() bool { return !pidAlive(sh) && !pidAlive(bg) },
		3*time.Second, 50*time.Millisecond,
		"the child shell and its background descendant must both be killed after host EOF")
}
