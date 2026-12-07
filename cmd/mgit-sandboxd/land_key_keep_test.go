package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// An existing attestation key is loaded and not replaced: the daemon builds its attestor more than once per
// start (review wiring, then land wiring), and a second call on the same host root must leave the key file
// exactly as the first call wrote it. A loader that generates a fresh key on every call would change the
// bytes and invalidate every attestation signed before.
func TestLoadOrGenerateAttestor_ExistingKeyIsNotReplaced(t *testing.T) {
	hostRoot := t.TempDir()
	clock := func() time.Time { return time.Now().UTC() }
	key := filepath.Join(hostRoot, "trust", "attestation-signing.key")

	_, err := loadOrGenerateAttestor(hostRoot, clock, testLogger())
	require.NoError(t, err)
	first, err := os.ReadFile(key) //nolint:gosec // G304: fixed key path inside this test-owned temp host root
	require.NoError(t, err)
	require.NotEmpty(t, first, "the first call must write a key")

	_, err = loadOrGenerateAttestor(hostRoot, clock, testLogger())
	require.NoError(t, err)
	second, err := os.ReadFile(key) //nolint:gosec // G304: fixed key path inside this test-owned temp host root
	require.NoError(t, err)
	require.True(t, bytes.Equal(first, second), "the second call replaced the existing key")
}
