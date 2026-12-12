package guest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hyper-swe/mgit/internal/buildinfo"
	"github.com/hyper-swe/mgit/internal/execwire"
)

// execKillGrace is how long a cancelled exec's process group has to exit
// after SIGTERM before the whole group gets SIGKILL. Refs: HSWE-17.7.3.2
const execKillGrace = 2 * time.Second

// execPipeBound is how long after a cancel the supervisor still waits on the
// exec's output pipes before closing them. It is longer than execKillGrace, so
// the group's SIGKILL comes first. Refs: HSWE-17.7.3.2.1
const execPipeBound = execKillGrace + time.Second

// Serve handles one exec connection: decode the request, stream the
// child's stdout/stderr as frames, and send a terminal result frame
// carrying the exit code and resource usage (reported to the host). The
// wire protocol is defined once in internal/execwire. Refs: FR-17.11
func (s *Supervisor) Serve(ctx context.Context, conn io.ReadWriter) error {
	req, err := execwire.ReadRequest(conn)
	if err != nil {
		return s.sendResult(conn, Outcome{}, err)
	}

	// One mutex serializes stdout/stderr frames on the shared conn.
	var mu sync.Mutex
	stdout := &frameWriter{mu: &mu, w: conn, kind: execwire.FrameStdout}
	stderr := &frameWriter{mu: &mu, w: conn, kind: execwire.FrameStderr}

	// The protocol sends nothing after the request frame (stdin rides inside
	// it), so any read result on the connection (EOF, error or data) means
	// the host is gone: cancel the exec, which stops the child's whole
	// process group. Only a real connection is watched; a plain reader
	// that is already drained would read EOF at once. Refs: HSWE-17.7.3.2
	execCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var hostGone atomic.Bool
	if nc, ok := conn.(net.Conn); ok {
		go func() {
			var b [1]byte
			_, _ = nc.Read(b[:])
			hostGone.Store(true)
			cancel()
		}()
	}

	outcome, execErr := s.Execute(execCtx, req, stdout, stderr)
	if hostGone.Load() {
		if s.Logger != nil {
			s.Logger.Warn("guest exec aborted: host closed the connection", "event", "exec_aborted",
				"reason", "host_eof", "grace_ms", execKillGrace.Milliseconds(), "group_killed", true)
		}
		return execErr // the connection is gone: no result frame to send
	}
	if s.Logger != nil {
		s.Logger.Info("guest exec served", "event", "exec",
			"exit_code", outcome.ExitCode,
			"user_time_ns", outcome.Usage.UserTime,
			"system_time_ns", outcome.Usage.SystemTime)
	}
	return s.sendResult(conn, outcome, execErr)
}

// sendResult writes the terminal result frame and returns execErr so a
// guest-side start failure both reaches the host and surfaces locally.
func (s *Supervisor) sendResult(w io.Writer, outcome Outcome, execErr error) error {
	// Every result names the protocol this guest speaks and its build, so the
	// daemon can refuse a mismatched pair at the first exchange instead of
	// meeting it later as a dropped connection. Refs: MGIT-158
	outcome.GuestProtocol = execwire.ProtocolVersion
	outcome.GuestBuild, _, _ = buildinfo.Resolve()
	frame := execwire.ResultFrame{Result: outcome}
	if execErr != nil {
		frame.Error = execErr.Error()
	}
	payload, err := json.Marshal(frame)
	if err != nil {
		return fmt.Errorf("guest serve: encode result: %w", err)
	}
	if err := execwire.WriteFrame(w, execwire.FrameResult, payload); err != nil {
		return fmt.Errorf("guest serve: write result: %w", err)
	}
	return execErr
}

// frameWriter emits each Write as one frame of a fixed kind, so the
// child's stdout/stderr stream to the host as they are produced. The
// shared mutex makes each header+payload pair atomic, so stdout and
// stderr frames never interleave on the connection.
type frameWriter struct {
	mu   *sync.Mutex
	w    io.Writer
	kind byte
}

// Write emits p as one frame.
func (f *frameWriter) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := execwire.WriteFrame(f.w, f.kind, p); err != nil {
		return 0, err
	}
	return len(p), nil
}
