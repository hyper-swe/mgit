//go:build linux

package reviewlaunch

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// superviseForProbe is the "--supervise" role of the test binary: a process
// that runs the launcher, and so is the supervisor, over an entrypoint that
// waits for its input to close.
func superviseForProbe(entrypoint, digest string) int {
	code, err := Run(Config{
		Entrypoint: entrypoint, SHA256: digest, Argv: []string{"--probe", "wait"},
		Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 71
	}
	return code
}

// waitingProcess is a started process that has printed "ready" and stays up
// until the test ends.
func waitingProcess(t *testing.T, args ...string) int {
	t.Helper()
	self, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, self, args...) //nolint:gosec // this test binary in one of its own roles
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = stdin.Close()
		assert.NoError(t, cmd.Wait(), "stderr: %s", stderr.String())
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		_ = stdin.Close()
		_ = cmd.Wait()
		if msg := stderr.String(); strings.Contains(msg, string(CodePolicyUnenforceable)) &&
			(strings.Contains(msg, "invalid argument") || strings.Contains(msg, "function not implemented")) {
			t.Skipf("seccomp user notification unavailable here: %s", msg)
		}
		t.Fatalf("the process never became ready: %v: %s", err, stderr.String())
	}
	require.Equal(t, "ready\n", line)
	return cmd.Process.Pid
}

// openMemory opens another process's memory for writing.
func openMemory(pid int) error {
	f, err := os.OpenFile(fmt.Sprintf("/proc/%d/mem", pid), os.O_RDWR, 0)
	if err != nil {
		return err
	}
	return f.Close()
}

// takeDescriptor takes a copy of another process's standard error.
func takeDescriptor(pid int) error {
	handle, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return fmt.Errorf("pidfd_open: %w", err)
	}
	defer func() { _ = unix.Close(handle) }()
	fd, err := unix.PidfdGetfd(handle, int(os.Stderr.Fd()), 0)
	if err != nil {
		return fmt.Errorf("pidfd_getfd: %w", err)
	}
	return unix.Close(fd)
}

// The supervisor decides which exec is allowed, so a process with the same
// user id must not be able to write its memory or take its descriptors. The
// test is the supervisor's parent: a ptrace_scope of 1 lets a parent through,
// so the refusal has to come from the supervisor itself. The same two calls
// against an ordinary child show that nothing else here refuses them.
func TestRun_SameUserCannotWriteTheSupervisorOrTakeItsDescriptors(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root is allowed through whatever the supervisor does")
	}
	ordinary := waitingProcess(t, "--probe", "wait")
	for name, access := range map[string]func(int) error{"memory": openMemory, "descriptor": takeDescriptor} {
		if err := access(ordinary); err != nil {
			t.Skipf("this system refuses %s access even to an ordinary child, so a refusal would prove nothing: %v", name, err)
		}
	}
	entrypoint, digest := stageBinary(t)
	supervisor := waitingProcess(t, "--supervise", entrypoint, digest)

	require.ErrorIs(t, openMemory(supervisor), os.ErrPermission, "the supervisor's memory opened for writing")

	err := takeDescriptor(supervisor)
	require.ErrorIs(t, err, os.ErrPermission, "a descriptor of the supervisor was taken")
	assert.ErrorContains(t, err, "pidfd_getfd")
}
