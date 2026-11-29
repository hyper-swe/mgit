package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The built binary reads the prefix file it is given. Board mode needs no
// API, so the same board is read with the prefix listed, with no prefix file
// and with a file the program must refuse.
func TestCLI_TicketPrefixFile(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "prtext")
	out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput() //nolint:gosec // G204: fixed build command into a test-owned directory
	require.NoError(t, err, string(out))
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		return path
	}
	terms := write("terms", digest(testTerm)+"\n")
	names := write("names", digest(idName)+"\n")
	board := write("board.json", `{"nodes":[{"id":"A-1","title":"Refs: `+idPrefix+`-41.7","updated_at":"2026-10-13T11:00:00Z"}]}`)

	tests := []struct {
		name, prefixes string
		code           int
		want           string
	}{
		{"the prefix is listed", write("listed", idPrefix+"\n"), 0, "0 hits"},
		{"no prefix file", filepath.Join(dir, "absent"), 0, "1 hits"},
		{"a line that is not a prefix", write("bad", "not a prefix\n"), 2, "NOT CHECKED"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := exec.Command(bin, "-board", board, "-terms", terms, "-names", names, "-ticket-prefixes", tt.prefixes) //nolint:gosec // G204: test-built CLI and test-owned inputs
			out, err := cmd.CombinedOutput()
			code := 0
			if err != nil {
				var exit *exec.ExitError
				require.True(t, errors.As(err, &exit), string(out))
				code = exit.ExitCode()
			}
			assert.Equal(t, tt.code, code, string(out))
			assert.Contains(t, string(out), tt.want)
		})
	}
}
