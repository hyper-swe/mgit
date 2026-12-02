package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// The attestor the loader returns signs with the key that is stored, not only a key file that is left alone.
// An attestation issued by the first attestor must verify with the attestor a later call returns on the same host
// root, and the other way round. A loader that left the key file alone but returned a service over a fresh,
// unstored key would sign with a key nothing could check after a restart.
func TestLoadOrGenerateAttestor_ReturnedAttestorSignsWithTheStoredKey(t *testing.T) {
	hostRoot := t.TempDir()
	clock := func() time.Time { return time.Now().UTC() }
	subject := model.AttestationSubject{
		SandboxID:   "01JXSBTESTSANDBOX0000000000",
		CommitHash:  "0123456789abcdef0123456789abcdef01234567",
		ContentHash: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}

	first, err := loadOrGenerateAttestor(hostRoot, clock, testLogger())
	require.NoError(t, err)
	second, err := loadOrGenerateAttestor(hostRoot, clock, testLogger())
	require.NoError(t, err)

	fromFirst, err := first.Attest(context.Background(), subject)
	require.NoError(t, err)
	require.NoError(t, second.Verify(context.Background(), fromFirst), "a later attestor must verify what the first one signed")

	fromSecond, err := second.Attest(context.Background(), subject)
	require.NoError(t, err)
	require.NoError(t, first.Verify(context.Background(), fromSecond), "the first attestor must verify what a later one signed")
	require.Equal(t, fromFirst.KeyID, fromSecond.KeyID, "both attestors must sign under the same key id")
}
