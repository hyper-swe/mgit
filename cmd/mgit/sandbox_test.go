package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/agentadapter"
	"github.com/hyper-swe/mgit/internal/controlproto"
	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/sandboxd"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
)

// fakeSandboxClient is an in-memory sandboxClient for command tests.
type fakeSandboxClient struct {
	launched     *model.SandboxLaunchOptions
	execTask     string
	verifyTask   string
	verifyReport *model.GuestViewReport
	execReq      model.ExecRequest
	removedTID   string
	removeForce  bool
	removeErr    error // fails Remove alone, leaving Status answerable

	listResult []model.SandboxInfo
	statusInfo *model.SandboxInfo
	// statusErr fails Status alone, leaving List answerable — the shape of a
	// daemon that holds other sandboxes but not the one asked for (MGIT-196).
	statusErr error
	// repoRoot and socket are what the fake answers to DaemonIdentity; empty
	// means a client that cannot name its daemon.
	repoRoot string
	socket   string
	// statusCalls counts Status lookups, so a test can assert a daemon that
	// just proved it cannot answer is not asked again (MGIT-133).
	statusCalls int
	execStdout  string
	execStderr  string
	execCode    int
	execErr     error
	opErr       error

	landedTID  string
	landResult *controlproto.LandResult

	grantsTID   string
	grantTID    string
	grantKey    string
	pending     []controlproto.PendingGrant
	grantResult *controlproto.GrantResult

	shellTask  string
	shellStdin string

	syncTask   string
	syncOpts   model.WorktreeSyncOptions
	syncReport *model.WorktreeSyncReport
	syncErr    error

	// echo* stand in for the daemon's echo verb (MGIT-175).
	echoBytes   []int
	echoResult  *controlproto.EchoResult
	echoRefusal string
	echoErr     error

	policyTID     string
	policyShowTID string
	policyEntries []string
	policyDrain   bool
	policyResult  *controlproto.PolicyResult

	exportTID    string
	exportReq    model.ArtifactExportRequest
	exportResult *model.ArtifactExportResult
	// execIdentity is the daemon's verdict the fake returns with an exec (MGIT-151).
	execIdentity *model.ExecIdentity
}

func (f *fakeSandboxClient) SetEgressPolicy(_ context.Context, taskID string, entries []string, drain bool) (*controlproto.PolicyResult, error) {
	if f.opErr != nil {
		return nil, f.opErr
	}
	f.policyTID, f.policyEntries, f.policyDrain = taskID, entries, drain
	return f.policyResult, nil
}

func (f *fakeSandboxClient) EgressPolicy(_ context.Context, taskID string) (*controlproto.PolicyResult, error) {
	if f.opErr != nil {
		return nil, f.opErr
	}
	f.policyShowTID = taskID
	return f.policyResult, nil
}

func (f *fakeSandboxClient) Launch(_ context.Context, opts model.SandboxLaunchOptions) (*model.SandboxInfo, error) {
	if f.opErr != nil {
		return nil, f.opErr
	}
	f.launched = &opts
	return &model.SandboxInfo{ID: "01JSB", TaskID: opts.TaskID, WorktreePath: opts.WorktreePath, State: model.StateCreated}, nil
}

// DaemonIdentity names the daemon this fake stands in for (MGIT-196).
func (f *fakeSandboxClient) DaemonIdentity() (repoRoot, socket string) { return f.repoRoot, f.socket }
func (f *fakeSandboxClient) Exec(_ context.Context, taskID string, req model.ExecRequest, stdout, stderr io.Writer) (sandboxd.ExecOutcome, error) {
	f.execTask, f.execReq = taskID, req
	if f.execErr != nil {
		return sandboxd.ExecOutcome{ExitCode: -1}, f.execErr
	}
	_, _ = io.WriteString(stdout, f.execStdout)
	_, _ = io.WriteString(stderr, f.execStderr)
	return sandboxd.ExecOutcome{ExitCode: f.execCode, Identity: f.execIdentity}, nil
}
func (f *fakeSandboxClient) List(context.Context) ([]model.SandboxInfo, error) {
	return f.listResult, f.opErr
}
func (f *fakeSandboxClient) Status(_ context.Context, taskID string) (*model.SandboxInfo, error) {
	f.statusCalls++
	if f.statusErr != nil {
		return nil, f.statusErr
	}
	if f.opErr != nil {
		return nil, f.opErr
	}
	if f.statusInfo != nil {
		return f.statusInfo, nil
	}
	return &model.SandboxInfo{ID: "01JSB", TaskID: taskID, State: model.StateRunning}, nil
}
func (f *fakeSandboxClient) Remove(_ context.Context, taskID string, force bool) error {
	f.removedTID, f.removeForce = taskID, force
	if f.removeErr != nil {
		return f.removeErr
	}
	return f.opErr
}
func (f *fakeSandboxClient) Shell(_ context.Context, taskID string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	f.shellTask = taskID
	if f.execErr != nil {
		return -1, f.execErr
	}
	// Echo the supplied stdin to stdout to model an interactive session, so
	// command tests can assert the stream is proxied.
	b, _ := io.ReadAll(stdin)
	f.shellStdin = string(b)
	_, _ = io.WriteString(stdout, f.execStdout)
	_, _ = io.WriteString(stderr, f.execStderr)
	return f.execCode, nil
}
func (f *fakeSandboxClient) Land(_ context.Context, taskID string) (*controlproto.LandResult, error) {
	f.landedTID = taskID
	if f.opErr != nil {
		return nil, f.opErr
	}
	if f.landResult != nil {
		return f.landResult, nil
	}
	return &controlproto.LandResult{Commits: 1, Branch: "task/" + taskID}, nil
}

func (f *fakeSandboxClient) Grants(_ context.Context, taskID string) ([]controlproto.PendingGrant, error) {
	f.grantsTID = taskID
	if f.opErr != nil {
		return nil, f.opErr
	}
	return f.pending, nil
}

func (f *fakeSandboxClient) Grant(_ context.Context, taskID, key string) (*controlproto.GrantResult, error) {
	f.grantTID, f.grantKey = taskID, key
	if f.opErr != nil {
		return nil, f.opErr
	}
	if f.grantResult != nil {
		return f.grantResult, nil
	}
	return &controlproto.GrantResult{Capability: "egress", DestIP: "203.0.113.7", DestPort: 443}, nil
}

// SyncWorktree records the sync request and returns the canned report. syncErr
// is separate from opErr so a sync test can induce a REFUSAL without also
// failing every other verb. Refs: MGIT-76
func (f *fakeSandboxClient) SyncWorktree(_ context.Context, taskID string, opts model.WorktreeSyncOptions) (*model.WorktreeSyncReport, error) {
	f.syncTask, f.syncOpts = taskID, opts
	return f.syncReport, f.syncErr
}

func (f *fakeSandboxClient) ExportArtifact(_ context.Context, taskID string,
	req model.ArtifactExportRequest) (*model.ArtifactExportResult, error) {
	f.exportTID, f.exportReq = taskID, req
	if f.opErr != nil {
		return nil, f.opErr
	}
	if f.exportResult != nil {
		return f.exportResult, nil
	}
	return &model.ArtifactExportResult{
		SandboxID: "01JSB", TaskID: taskID, GuestPath: req.GuestPath, HostPath: req.HostPath,
		ManifestPath: req.HostPath + ".mgit-export.json", Files: 3, Bytes: 4096, TreeHash: "abc123",
	}, nil
}

// runSandbox executes the sandbox command tree with the given args and a
// connector, capturing stdout+stderr.
func runSandbox(connect connectFunc, args ...string) (string, error) {
	cmd := newSandboxCmd(connect)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func okConnect(c sandboxClient) connectFunc {
	return func(context.Context) (sandboxClient, error) { return c, nil }
}

// TestSandboxCmd_Help verifies the command group and every subcommand are
// registered and documented.
func TestSandboxCmd_Help(t *testing.T) {
	out, err := runSandbox(okConnect(&fakeSandboxClient{}), "--help")
	require.NoError(t, err)
	for _, sub := range []string{"launch", "exec", "land", "list", "remove", "status", "published"} {
		assert.Contains(t, out, sub, "help lists the %s subcommand", sub)
	}
}

// TestSandboxLand_ReportsResult verifies the land command requires --task,
// routes the task to the client, and reports the landed commit count/branch.
func TestSandboxLand_ReportsResult(t *testing.T) {
	t.Run("lands", func(t *testing.T) {
		fc := &fakeSandboxClient{landResult: &controlproto.LandResult{Commits: 2, Branch: "task/MGIT-1"}}
		out, err := runSandbox(okConnect(fc), "land", "--task", "MGIT-1")
		require.NoError(t, err)
		assert.Equal(t, "MGIT-1", fc.landedTID)
		assert.Contains(t, out, "Landed 2 commit(s)")
		assert.Contains(t, out, "task/MGIT-1")
	})
	t.Run("nothing_new", func(t *testing.T) {
		fc := &fakeSandboxClient{landResult: &controlproto.LandResult{Commits: 0}}
		out, err := runSandbox(okConnect(fc), "land", "--task", "MGIT-1")
		require.NoError(t, err)
		assert.Contains(t, out, "Nothing to land")
	})
	t.Run("json", func(t *testing.T) {
		fc := &fakeSandboxClient{landResult: &controlproto.LandResult{Commits: 1, Branch: "task/MGIT-1"}}
		out, err := runSandbox(okConnect(fc), "land", "--task", "MGIT-1", "--json")
		require.NoError(t, err)
		assert.Contains(t, out, `"commits":1`)
	})
	t.Run("requires_task", func(t *testing.T) {
		_, err := runSandbox(okConnect(&fakeSandboxClient{}), "land")
		assert.Error(t, err)
	})
	t.Run("op_error", func(t *testing.T) {
		_, err := runSandbox(okConnect(&fakeSandboxClient{opErr: model.ErrSandboxNotFound}), "land", "--task", "MGIT-1")
		assert.Error(t, err)
	})
}

// TestSandboxExec_StreamsAndPropagatesExit verifies exec streams stdout/
// stderr from the (fake) daemon and propagates a non-zero exit code as an
// exitError carrying that status.
func TestSandboxExec_StreamsAndPropagatesExit(t *testing.T) {
	fc := &fakeSandboxClient{execStdout: "hello\n", execStderr: "warn\n", execCode: 3}
	out, err := runSandbox(okConnect(fc), "exec", "--task", "MGIT-1", "--", "echo", "hello")

	assert.Contains(t, out, "hello\n", "stdout is streamed")
	assert.Contains(t, out, "warn\n", "stderr is streamed")
	var ee *exitError
	require.ErrorAs(t, err, &ee, "a non-zero guest exit propagates as exitError")
	assert.Equal(t, 3, ee.code)
	assert.Equal(t, "MGIT-1", fc.execTask)
	assert.Equal(t, []string{"echo", "hello"}, fc.execReq.Command, "argv passed as a list (no shell)")
}

// TestSandboxExec_ZeroExit_NoError verifies a clean exit returns no error.
func TestSandboxExec_ZeroExit_NoError(t *testing.T) {
	_, err := runSandbox(okConnect(&fakeSandboxClient{execCode: 0}), "exec", "--task", "MGIT-1", "--", "true")
	require.NoError(t, err)
}

// TestSandboxExec_HostEnvNotForwarded verifies only explicit --env entries
// are sent; the host environment is never forwarded into the guest.
func TestSandboxExec_HostEnvNotForwarded(t *testing.T) {
	t.Setenv("MGIT_SECRET", "do-not-leak")
	fc := &fakeSandboxClient{}
	_, err := runSandbox(okConnect(fc), "exec", "--task", "MGIT-1", "--env", "FOO=bar", "--", "env")
	require.NoError(t, err)
	assert.Equal(t, []string{"FOO=bar"}, fc.execReq.Env, "only explicit --env is sent")
	for _, e := range fc.execReq.Env {
		assert.NotContains(t, e, "do-not-leak", "host env must not leak into the guest")
	}
}

// TestSandboxCmd_BackendUnavailable_FailsClearly verifies that when the
// daemon/backend cannot be reached, exec fails clearly and runs nothing —
// no silent local fallback.
func TestSandboxCmd_BackendUnavailable_FailsClearly(t *testing.T) {
	fc := &fakeSandboxClient{}
	failConnect := func(context.Context) (sandboxClient, error) {
		return nil, assert.AnError
	}
	out, err := runSandbox(failConnect, "exec", "--task", "MGIT-1", "--", "rm", "-rf", "/")
	require.Error(t, err)
	assert.Contains(t, out, "mgit sandbox:", "the failure is reported clearly")
	assert.Empty(t, fc.execTask, "nothing was executed when the backend was unavailable")
	var ee *exitError
	assert.False(t, errors.As(err, &ee), "an unavailable backend is a plain failure, not a guest exit code")
}

// TestSandboxCmd_FlagWiring verifies each subcommand's flags wire through
// to the client call.
func TestSandboxCmd_FlagWiring(t *testing.T) {
	t.Run("launch", func(t *testing.T) {
		fc := &fakeSandboxClient{}
		_, err := runSandbox(okConnect(fc), "launch",
			"--task", "MGIT-2", "--worktree", "/w", "--image", "img@sha256:"+strings.Repeat("a", 64),
			"--network", "allowlist", "--allow", "example.com")
		require.NoError(t, err)
		require.NotNil(t, fc.launched)
		assert.Equal(t, "MGIT-2", fc.launched.TaskID)
		assert.Equal(t, "/w", fc.launched.WorktreePath)
		assert.Equal(t, "allowlist", fc.launched.Network.Mode)
		assert.Equal(t, []string{"example.com"}, fc.launched.Network.Allowlist)
	})
	t.Run("launch_missing_required", func(t *testing.T) {
		_, err := runSandbox(okConnect(&fakeSandboxClient{}), "launch", "--task", "MGIT-2")
		assert.Error(t, err, "missing --worktree/--image is rejected")
	})
	t.Run("remove_force", func(t *testing.T) {
		fc := &fakeSandboxClient{}
		_, err := runSandbox(okConnect(fc), "remove", "MGIT-3", "--force")
		require.NoError(t, err)
		assert.Equal(t, "MGIT-3", fc.removedTID)
		assert.True(t, fc.removeForce)
	})
	t.Run("exec_missing_task", func(t *testing.T) {
		_, err := runSandbox(okConnect(&fakeSandboxClient{}), "exec", "--", "ls")
		assert.Error(t, err, "exec without --task is rejected")
	})
	t.Run("launch_publish_ports", func(t *testing.T) {
		fc := &fakeSandboxClient{}
		_, err := runSandbox(okConnect(fc), "launch",
			"--task", "MGIT-2", "--worktree", "/w", "--image", "img@sha256:"+strings.Repeat("a", 64),
			"--publish", "8080:3000", "--publish", "9090")
		require.NoError(t, err)
		require.NotNil(t, fc.launched)
		assert.Equal(t, []model.PortPublish{
			{HostPort: 8080, GuestPort: 3000},
			{HostPort: 9090, GuestPort: 9090},
		}, fc.launched.PublishPorts, "HOST:GUEST and bare PORT both parse")
	})
	t.Run("launch_publish_privileged_rejected", func(t *testing.T) {
		fc := &fakeSandboxClient{}
		_, err := runSandbox(okConnect(fc), "launch",
			"--task", "MGIT-2", "--worktree", "/w", "--image", "img@sha256:"+strings.Repeat("a", 64),
			"--publish", "80:3000")
		require.Error(t, err, "a privileged host port is rejected before the RPC")
		assert.Nil(t, fc.launched, "no launch is sent when --publish is invalid")
	})
	t.Run("launch_publish_malformed_rejected", func(t *testing.T) {
		fc := &fakeSandboxClient{}
		_, err := runSandbox(okConnect(fc), "launch",
			"--task", "MGIT-2", "--worktree", "/w", "--image", "img@sha256:"+strings.Repeat("a", 64),
			"--publish", "notaport")
		require.Error(t, err)
		assert.Nil(t, fc.launched)
	})
}

// TestSandboxPublished_ListsPorts verifies the published command reports a
// task sandbox's one-way port mappings (SEC-09). Refs: SEC-09
func TestSandboxPublished_ListsPorts(t *testing.T) {
	t.Run("human", func(t *testing.T) {
		fc := &fakeSandboxClient{statusInfo: &model.SandboxInfo{
			ID: "01JSB", TaskID: "MGIT-1", State: model.StateRunning,
			PublishPorts: []model.PortPublish{{HostPort: 8080, GuestPort: 3000}},
		}}
		out, err := runSandbox(okConnect(fc), "published", "MGIT-1")
		require.NoError(t, err)
		assert.Equal(t, "MGIT-1", fc.statusInfo.TaskID)
		assert.Contains(t, out, "127.0.0.1:8080 -> guest:3000")
	})
	t.Run("none", func(t *testing.T) {
		out, err := runSandbox(okConnect(&fakeSandboxClient{}), "published", "MGIT-9")
		require.NoError(t, err)
		assert.Contains(t, out, "no published ports")
	})
	t.Run("json", func(t *testing.T) {
		fc := &fakeSandboxClient{statusInfo: &model.SandboxInfo{
			ID: "01JSB", TaskID: "MGIT-1", State: model.StateRunning,
			PublishPorts: []model.PortPublish{{HostPort: 8080, GuestPort: 3000}},
		}}
		out, err := runSandbox(okConnect(fc), "published", "MGIT-1", "--json")
		require.NoError(t, err)
		var got []model.PortPublish
		require.NoError(t, json.Unmarshal([]byte(out), &got))
		assert.Equal(t, []model.PortPublish{{HostPort: 8080, GuestPort: 3000}}, got)
	})
	t.Run("op_error_surfaces", func(t *testing.T) {
		_, err := runSandbox(okConnect(&fakeSandboxClient{opErr: model.ErrSandboxNotFound}), "published", "MGIT-x")
		assert.Error(t, err)
	})
}

// TestSandboxCmd_JSONOutput verifies --json structured output for list and
// status.
func TestSandboxCmd_JSONOutput(t *testing.T) {
	t.Run("launch", func(t *testing.T) {
		fc := &fakeSandboxClient{}
		// A real path: the daemon echoes the worktree back and launch writes the
		// agent env block into it; an unwritable fixture path would warn into
		// the captured stream and break the JSON.
		out, err := runSandbox(okConnect(fc), "launch",
			"--task", "MGIT-4", "--worktree", t.TempDir(), "--image", "img@sha256:"+strings.Repeat("a", 64),
			"--json")
		require.NoError(t, err)
		var got model.SandboxInfo
		require.NoError(t, json.Unmarshal([]byte(out), &got))
		assert.Equal(t, "MGIT-4", got.TaskID, "launch --json was previously untested; status/list --json covered the same writeSandbox path but not this call site")
	})
	t.Run("list", func(t *testing.T) {
		fc := &fakeSandboxClient{listResult: []model.SandboxInfo{{ID: "01JSB", TaskID: "MGIT-1", State: model.StateRunning}}}
		out, err := runSandbox(okConnect(fc), "list", "--json")
		require.NoError(t, err)
		var got []model.SandboxInfo
		require.NoError(t, json.Unmarshal([]byte(out), &got))
		require.Len(t, got, 1)
		assert.Equal(t, "MGIT-1", got[0].TaskID)
	})
	t.Run("status", func(t *testing.T) {
		out, err := runSandbox(okConnect(&fakeSandboxClient{}), "status", "MGIT-9", "--json")
		require.NoError(t, err)
		var got model.SandboxInfo
		require.NoError(t, json.Unmarshal([]byte(out), &got))
		assert.Equal(t, "MGIT-9", got.TaskID)
	})
	t.Run("list_empty_human", func(t *testing.T) {
		out, err := runSandbox(okConnect(&fakeSandboxClient{}), "list")
		require.NoError(t, err)
		assert.Contains(t, out, "no sandboxes")
	})
}

// TestSandboxList_HumanOutput_ListsEachSandbox covers the populated-list
// human-readable path: TestSandboxCmd_JSONOutput's "list_empty_human" case
// already proved the empty message, and its "list" case only asserted the
// --json form, leaving the tab-separated human line for a populated list
// unverified. Refs: MGIT-61.13
func TestSandboxList_HumanOutput_ListsEachSandbox(t *testing.T) {
	fc := &fakeSandboxClient{listResult: []model.SandboxInfo{
		{ID: "01JSB", TaskID: "MGIT-1", State: model.StateRunning},
		{ID: "01JSC", TaskID: "MGIT-2", State: model.StateCreated},
	}}
	out, err := runSandbox(okConnect(fc), "list")
	require.NoError(t, err)
	assert.Contains(t, out, "MGIT-1\trunning\t01JSB")
	assert.Contains(t, out, "MGIT-2\tcreated\t01JSC")
}

// TestSandboxStatus_HumanOutput_ReportsTheSandbox covers status's
// non-JSON path: TestSandboxCmd_JSONOutput only exercised --json.
// Refs: MGIT-61.13
func TestSandboxStatus_HumanOutput_ReportsTheSandbox(t *testing.T) {
	fc := &fakeSandboxClient{statusInfo: &model.SandboxInfo{
		ID: "01JSB", TaskID: "MGIT-1", State: model.StateRunning,
	}}
	out, err := runSandbox(okConnect(fc), "status", "MGIT-1")
	require.NoError(t, err)
	assert.Contains(t, out, "MGIT-1\trunning\t01JSB")
}

// TestSandboxRemove_TearsDownAndReportsSuccess covers remove's success path
// end to end at the cmd layer (only the op-error case was previously
// tested, via TestSandboxCmd_OpError_Surfaces): the task id and --force
// both reach the client, and the confirmation line names the task.
// Refs: MGIT-61.13
func TestSandboxRemove_TearsDownAndReportsSuccess(t *testing.T) {
	t.Run("default_no_force", func(t *testing.T) {
		fc := &fakeSandboxClient{}
		out, err := runSandbox(okConnect(fc), "remove", "MGIT-1")
		require.NoError(t, err)
		assert.Equal(t, "MGIT-1", fc.removedTID)
		assert.False(t, fc.removeForce, "--force defaults to false")
		assert.Contains(t, out, "Removed sandbox for task MGIT-1")
	})
	t.Run("force", func(t *testing.T) {
		fc := &fakeSandboxClient{}
		_, err := runSandbox(okConnect(fc), "remove", "MGIT-2", "--force")
		require.NoError(t, err)
		assert.Equal(t, "MGIT-2", fc.removedTID)
		assert.True(t, fc.removeForce, "--force reaches the client")
	})
}

// TestSandboxCmd_OpError_Surfaces verifies a daemon-side error surfaces on
// the non-streaming verbs.
func TestSandboxCmd_OpError_Surfaces(t *testing.T) {
	for _, args := range [][]string{{"status", "MGIT-x"}, {"list"}, {"remove", "MGIT-x"}} {
		_, err := runSandbox(okConnect(&fakeSandboxClient{opErr: model.ErrSandboxNotFound}), args...)
		assert.Error(t, err, "op error surfaces for %v", args)
	}
}

// TestSandboxCmd_ProductionTreeBuilds verifies the production command group
// (wired to the real connector) builds and documents its help without
// touching a daemon.
func TestSandboxCmd_ProductionTreeBuilds(t *testing.T) {
	cmd := sandboxCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--help"})
	require.NoError(t, cmd.Execute())
	assert.Contains(t, out.String(), "microVM sandbox")
}

// TestExitError_Message verifies the exit-status error renders its code.
func TestExitError_Message(t *testing.T) {
	assert.Contains(t, (&exitError{code: 7}).Error(), "7")
}

// TestRuntimeBase verifies XDG_RUNTIME_DIR is preferred, with a temp-dir
// fallback.
func TestRuntimeBase(t *testing.T) {
	t.Run("xdg_set", func(t *testing.T) {
		t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
		assert.Equal(t, "/run/user/1000", runtimeBase())
	})
	t.Run("xdg_unset", func(t *testing.T) {
		t.Setenv("XDG_RUNTIME_DIR", "")
		assert.Equal(t, os.TempDir(), runtimeBase())
	})
}

// TestLocateSandboxd verifies the lookup returns either a path or a clear
// not-found error (never panics), independent of install layout.
func TestLocateSandboxd(t *testing.T) {
	path, err := locateSandboxd()
	if err != nil {
		assert.Contains(t, err.Error(), "not found")
	} else {
		assert.NotEmpty(t, path)
	}
}

// TestResolveSandboxPaths verifies path derivation: durable host config
// under .mgit, a short owner-only runtime dir for the socket, and a clear
// error outside a repository.
func TestResolveSandboxPaths(t *testing.T) {
	// A SHORT base, as a real runtime dir is: macOS's t.TempDir() is long
	// enough that the socket under it could never be bound, and such a base
	// is now refused outright (MGIT-240, covered in sandbox_socket_path_test).
	xdg, err := os.MkdirTemp("/tmp", "rsp")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(xdg) }) // a scratch dir this test made
	t.Setenv("XDG_RUNTIME_DIR", xdg)
	repo := t.TempDir()
	t.Run("not_a_repo", func(t *testing.T) {
		_, err := resolveSandboxPaths(repo)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not an mgit repository")
	})
	t.Run("repo", func(t *testing.T) {
		require.NoError(t, mkMgitDir(repo))
		p, err := resolveSandboxPaths(repo)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(repo, ".mgit", "sandbox"), p.hostRoot)
		assert.True(t, strings.HasSuffix(p.socket, "d.sock"))
		// The suffix mgit derives below the runtime base must stay short, so
		// the socket fits the unix sun_path limit (~104) on a short base
		// like /run/user/<uid>.
		assert.Less(t, len(p.socket)-len(xdg), 40, "derived runtime suffix must stay short for sun_path")
	})
}

func mkMgitDir(repo string) error {
	return os.MkdirAll(filepath.Join(repo, ".mgit"), 0o700)
}

func (f *fakeSandboxClient) VerifyGuestView(_ context.Context, taskID string) (*model.GuestViewReport, error) {
	f.verifyTask = taskID
	if f.verifyReport == nil {
		return nil, errors.New("fake client: no guest view configured")
	}
	return f.verifyReport, nil
}

// `sandbox status <task>` answered "sandbox not found" from a daemon it never
// named, so one task could be running (asked through the repository that
// launched it) and not found (asked through a copy of the tree, or through
// another spelling of the same path) with nothing on screen to tell the two
// apart. The report also read a --json/plain difference into what was a cwd
// difference; both forms refuse in the same words. Refs: MGIT-196, FEAT-7.28
func TestSandboxStatus_NotFound_NamesTheDaemonAsked_PlainAndJSONAlike(t *testing.T) {
	newFake := func() *fakeSandboxClient {
		return &fakeSandboxClient{
			statusErr: fmt.Errorf("%w: task %q", model.ErrSandboxNotFound, "T-2"),
			repoRoot:  filepath.FromSlash("/repo"), socket: filepath.FromSlash("/run/d.sock"),
			listResult: []model.SandboxInfo{{ID: "s1", TaskID: "T-1",
				WorktreePath: filepath.FromSlash("/w1"), State: model.StateCreated}},
		}
	}
	_, errPlain := runSandbox(okConnect(newFake()), "status", "T-2")
	_, errJSON := runSandbox(okConnect(newFake()), "status", "T-2", "--json")
	require.Error(t, errPlain)
	require.Error(t, errJSON)
	assert.Equal(t, errPlain.Error(), errJSON.Error(), "--json must refuse in the same words")
	assert.ErrorIs(t, errPlain, model.ErrSandboxNotFound, "the sentinel survives the explanation")
	for _, want := range []string{
		`sandbox not found: task "T-2"`,
		"the daemon of repository " + filepath.FromSlash("/repo"),
		filepath.FromSlash("/run/d.sock"),
		"1 sandbox",
		"T-1 at " + filepath.FromSlash("/w1") + " (created)",
		"mgit sandbox daemons",
	} {
		assert.Contains(t, errPlain.Error(), want)
	}
}

// Launch writes agent files under <worktree>/.mgit, which made a plain
// directory look like a repository of its own (MGIT-196). It now also records
// which repository's daemon registered the sandbox, so verbs run from inside
// the directory reach that daemon — and says so when it cannot. Refs: MGIT-196
func TestSandboxLaunch_RecordsTheOwningRepositoryInTheWorktree(t *testing.T) {
	wt := t.TempDir()
	fc := &fakeSandboxClient{repoRoot: filepath.FromSlash("/repo"), socket: filepath.FromSlash("/run/d.sock")}
	_, err := runSandbox(okConnect(fc), "launch", "--task-id", "T-1", "--worktree", wt, "--image", "base@sha256:abc")
	require.NoError(t, err)

	owner, ok, err := gitstore.ReadSandboxOwner(wt)
	require.NoError(t, err)
	require.True(t, ok, "launch must record its owner")
	assert.Equal(t, filepath.FromSlash("/repo"), owner.RepoRoot)
	assert.Equal(t, "T-1", owner.Task)

	t.Run("a_record_that_could_not_be_written_is_said", func(t *testing.T) {
		wt := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(wt, ".mgit"), []byte("a file where the directory goes"), 0o600))
		fc := &fakeSandboxClient{repoRoot: filepath.FromSlash("/repo"), socket: filepath.FromSlash("/run/d.sock")}
		out, err := runSandbox(okConnect(fc), "launch", "--task-id", "T-1", "--worktree", wt, "--image", "base@sha256:abc")
		require.NoError(t, err, "the sandbox is registered; the missing record is a warning")
		assert.Contains(t, out, "could not record the owning repository")
	})
}

// MGIT-151 is open: every guest exec — this verb's and `mgit run`'s — runs as
// root. Until it lands the help says so (FEAT-7.28's third ask). Refs: MGIT-196, MGIT-151
// `sandbox remove` retires the binding; the owner record launch wrote into the
// worktree goes with it, so a later doctor there does not ask about a task
// that no longer exists — while a record naming another task is left alone.
// Refs: MGIT-196
func TestSandboxRemove_ClearsTheOwnerRecordOfThatTask(t *testing.T) {
	tests := []struct {
		name     string
		recorded string // task the owner file names
		removed  string // task removed
		wantGone bool
	}{
		{name: "the_removed_task's_record_goes", recorded: "T-1", removed: "T-1", wantGone: true},
		{name: "another_task's_record_stays", recorded: "T-2", removed: "T-1", wantGone: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wt := t.TempDir()
			require.NoError(t, gitstore.WriteSandboxOwner(wt, gitstore.SandboxOwner{RepoRoot: "/repo", Task: tt.recorded}))
			fc := &fakeSandboxClient{statusInfo: &model.SandboxInfo{ID: "01JSB", TaskID: tt.removed, WorktreePath: wt, State: model.StateCreated}}
			_, err := runSandbox(okConnect(fc), "remove", tt.removed)
			require.NoError(t, err)
			assert.Equal(t, tt.removed, fc.removedTID)
			_, ok, err := gitstore.ReadSandboxOwner(wt)
			require.NoError(t, err)
			assert.Equal(t, !tt.wantGone, ok)
		})
	}
}

// TestSandboxLaunch_MalformedTaskID_NamesTheGrammarBeforeDialing: the CLI
// already knows the task-id grammar, so a malformed id is refused with the
// rule before any daemon is dialed — the launch never reaches the client.
// Refs: MGIT-207
func TestSandboxLaunch_MalformedTaskID_NamesTheGrammarBeforeDialing(t *testing.T) {
	fc := &fakeSandboxClient{}
	t.Chdir(newRepo(t))

	_, err := runSandbox(okConnect(fc), "launch", "--task", "T99", "--worktree", "/w")

	require.Error(t, err)
	assert.Contains(t, err.Error(), `"T99"`)
	assert.Contains(t, err.Error(), "must match", "the accepted grammar is named")
	assert.Nil(t, fc.launched, "nothing is sent for an id the model would refuse")
}

// TestSandboxRemove_TakesTheGeneratedBlocksWithIt: after a sandbox is gone,
// no generated block may still tell an agent its shell is routed into a
// microVM. The user's own text stays byte for byte, and a file that held
// nothing but the block goes with it. Refs: HSWE-47.8
func TestSandboxRemove_TakesTheGeneratedBlocksWithIt(t *testing.T) {
	wt := t.TempDir()
	const mine = "# Project directives\n\nKeep this line.\n"
	agents := filepath.Join(wt, agentadapter.AgentsMdFile)
	claude := filepath.Join(wt, agentadapter.ClaudeMdFile)
	require.NoError(t, os.WriteFile(agents, []byte(mine), 0o600))
	require.NoError(t, agentadapter.UpsertAgentsMd(wt, agentadapter.SandboxEnv{WorktreePath: wt}))
	require.NoError(t, agentadapter.UpsertClaudeMd(wt, agentadapter.SandboxEnv{WorktreePath: wt}))
	fc := &fakeSandboxClient{statusInfo: &model.SandboxInfo{ID: "01JSB", TaskID: "MGIT-1", WorktreePath: wt}}

	_, err := runSandbox(okConnect(fc), "remove", "MGIT-1")
	require.NoError(t, err)

	assert.Equal(t, mine, readWorktreeFile(t, agents), "only the generated block is taken out")
	_, err = os.Stat(claude)
	assert.True(t, os.IsNotExist(err), "a file that held only the block is removed")
}

// TestSandboxRemove_FailureLeavesTheBlocks: a sandbox that was not removed
// is still there, so its block stays. Refs: HSWE-47.8
func TestSandboxRemove_FailureLeavesTheBlocks(t *testing.T) {
	wt := t.TempDir()
	require.NoError(t, agentadapter.UpsertAgentsMd(wt, agentadapter.SandboxEnv{WorktreePath: wt}))
	before := readWorktreeFile(t, filepath.Join(wt, agentadapter.AgentsMdFile))
	fc := &fakeSandboxClient{
		statusInfo: &model.SandboxInfo{ID: "01JSB", TaskID: "MGIT-1", WorktreePath: wt},
	}
	fc.removeErr = errors.New("the daemon refused")

	_, err := runSandbox(okConnect(fc), "remove", "MGIT-1")
	require.Error(t, err)

	assert.Equal(t, before, readWorktreeFile(t, filepath.Join(wt, agentadapter.AgentsMdFile)))
}

func readWorktreeFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // a file this test wrote
	require.NoError(t, err)
	return string(b)
}
