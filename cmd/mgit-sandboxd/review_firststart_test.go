//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/controlproto"
	"github.com/hyper-swe/mgit/internal/reviewprep"
	"github.com/hyper-swe/mgit/internal/sandboxd"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
)

// The first daemon on a new host root must serve review prepare. A request
// that names a map nobody installed is answered by the review service with its
// own refusal envelope; a daemon with no review service answers with an
// "is not served" error instead. Refs: FEAT-3.347.1.8
func TestRun_FirstDaemonOnANewHostRoot_ServesReviewPrepare(t *testing.T) {
	// The Linux default backend is not selected without /dev/kvm, and the
	// daemon would exit before it opened its socket.
	if _, kerr := os.Stat("/dev/kvm"); kerr != nil {
		t.Skip("needs /dev/kvm: the Linux default backend cannot be selected without it")
	}
	repoRoot := t.TempDir()
	repo, err := gitstore.Init(repoRoot, func() time.Time { return time.Now().UTC() })
	require.NoError(t, err)
	require.NoError(t, repo.Close())
	hostRoot := filepath.Join(repoRoot, ".mgit", "sandbox")
	require.NoError(t, os.MkdirAll(hostRoot, 0o700))
	// A unix socket path has a short length limit, so not under t.TempDir.
	sockDir, err := os.MkdirTemp("", "rk")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.Remove(sockDir) })
	socket := filepath.Join(sockDir, "d.sock")
	// Selecting that backend looks for a firecracker binary and boots nothing
	// until a sandbox launches, so a file of that name is enough for a daemon
	// that only answers review prepare.
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "firecracker"), []byte("#!/bin/sh\nexit 1\n"), 0o755)) //nolint:gosec // a stand-in executable
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	var out, logs bytes.Buffer
	exited := make(chan int, 1)
	go func() {
		exited <- run([]string{
			"--socket", socket, "--host-root", hostRoot, "--repo-root", repoRoot,
			"--work-dir", t.TempDir(), "--idle-grace", "3s",
		}, &out, &logs)
	}()
	// The daemon leaves on its own after the idle grace. logs is read only then.
	stopped := false
	waitExit := func() {
		if stopped {
			return
		}
		select {
		case code := <-exited:
			stopped = true
			assert.Equal(t, 0, code, logs.String())
		case <-time.After(60 * time.Second):
			t.Error("the daemon did not exit after its idle grace")
		}
	}
	t.Cleanup(waitExit)

	require.Eventually(t, func() bool {
		_, serr := os.Stat(socket)
		return serr == nil
	}, 20*time.Second, 20*time.Millisecond, "the daemon did not open its socket")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client := sandboxd.NewClient(socket, func() time.Time { return time.Now().UTC() })
	_, err = client.ReviewPrepare(ctx, controlproto.ReviewPrepareArgs{
		Profile: reviewprep.Profile, MappingID: "no-such-map",
		Image:         "reviewer@sha256:" + strings.Repeat("a", 64),
		BindingDigest: strings.Repeat("b", 64), BundleDigest: strings.Repeat("c", 64),
		BundleDir: t.TempDir(), Nonce: "nonce-0123456789abcdef",
	})

	var refusal *reviewprep.Error
	require.True(t, errors.As(err, &refusal), "want the review service's refusal, got: %v", err)
	assert.Equal(t, reviewprep.CodeMappingMismatch, refusal.Code)
	assert.False(t, refusal.ReviewerStarted)

	waitExit()
	assert.NotContains(t, logs.String(), "review prepare is not served")
	key, err := os.Stat(filepath.Join(hostRoot, "trust", "attestation-signing.key"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), key.Mode().Perm(), "the private key is owner-only")
}
