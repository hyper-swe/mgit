package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runCLISplit executes one mgit command and returns what reached stdout and
// stderr separately. Both the process's real stdout and cobra's writer count as
// stdout, so a line printed either way is seen.
func runCLISplit(t *testing.T, args ...string) (stdout, stderr string, runErr error) {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)

	saved := os.Stdout
	os.Stdout = w
	done := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, r)
		done <- buf.String()
	}()

	var cobraOut, cobraErr bytes.Buffer
	root := rootCmd()
	root.SetOut(&cobraOut)
	root.SetErr(&cobraErr)
	root.SetArgs(args)
	runErr = root.Execute()

	os.Stdout = saved
	require.NoError(t, w.Close())
	stdout = <-done + cobraOut.String()
	require.NoError(t, r.Close())
	return stdout, cobraErr.String(), runErr
}

// TestSandboxBaseFrom_JSON_StdoutIsOneDocument pins that with --json a script
// can parse all of stdout: the trust-root notice, the release announcement and
// the layer progress go to stderr. The repository is new, so the first compose
// also creates the trust root.
func TestSandboxBaseFrom_JSON_StdoutIsOneDocument(t *testing.T) {
	tests := []struct {
		name    string
		release bool // no reference given: compose the release's recorded base
	}{
		{"reference given", false},
		{"release base", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, ref := fakeImageServer(t, map[string]string{
				"bin/sh": "#!/bin/sh", "etc/os-release": "ID=debian",
				"usr/lib/x86_64-linux-gnu/libc.so.6": "glibc",
			})
			defer srv.Close()
			repo := newRepo(t)

			args := []string{"sandbox", "base", "from", "--plain-http", "--json"}
			if tt.release {
				pinRecordTo(t, repo, ref)
			} else {
				args = append(args, ref)
			}
			args = append(args, "--guest-bin-dir", fakeGuestBins(t))
			t.Chdir(repo)

			stdout, stderr, err := runCLISplit(t, args...)
			require.NoError(t, err, "stdout: %s\nstderr: %s", stdout, stderr)

			var doc map[string]any
			require.NoError(t, json.Unmarshal([]byte(stdout), &doc), "stdout was %q", stdout)
			assert.NotEmpty(t, doc["image_ref"])

			assert.Contains(t, stderr, "trust root:")
			assert.Contains(t, stderr, "extracting layer")
			if tt.release {
				assert.Contains(t, stderr, "smoke-tested with")
			}
		})
	}
}

// TestSandboxBaseSet_JSON_StdoutIsOneDocument pins the same for `base set`,
// whose first run in a repository also creates the trust root. Refs: MGIT-352
func TestSandboxBaseSet_JSON_StdoutIsOneDocument(t *testing.T) {
	repo := newRepo(t)
	tree := userspaceTree(t)
	bins := fakeGuestBins(t)
	t.Chdir(repo)

	stdout, stderr, err := runCLISplit(t, "sandbox", "base", "set", tree,
		"--guest-bin-dir", bins, "--json")
	require.NoError(t, err, "stdout: %s\nstderr: %s", stdout, stderr)

	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(stdout), &doc), "stdout was %q", stdout)
	assert.NotEmpty(t, doc["image_ref"])
	assert.Contains(t, stderr, "trust root:")
}
