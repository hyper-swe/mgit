package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/sandboxd/attest"
)

// The attestor the loader returns signs with the key that is stored, not only a key file that is left alone.
// An attestation issued by the loader's attestor must verify with a service built from the key file on the same host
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
	// The second attestor is built straight from the key file on the host root, the way a restarted daemon would
	// read it, so it holds the stored key and nothing the first attestor made in memory.
	stored, err := attest.NewService(hostRoot, clock)
	require.NoError(t, err)

	fromFirst, err := first.Attest(context.Background(), subject)
	require.NoError(t, err)
	require.NoError(t, stored.Verify(context.Background(), fromFirst), "the stored key must verify what the loader's attestor signed")

	fromStored, err := stored.Attest(context.Background(), subject)
	require.NoError(t, err)
	require.NoError(t, first.Verify(context.Background(), fromStored), "the loader's attestor must verify what the stored key signed")
	require.Equal(t, fromFirst.KeyID, fromStored.KeyID, "both must sign under the same key id")

	// The first call above generated the key. The key file exists now, so this call takes the load branch, and the
	// attestor it returns is held to the same stored key.
	loaded, err := loadOrGenerateAttestor(hostRoot, clock, testLogger())
	require.NoError(t, err)

	fromLoaded, err := loaded.Attest(context.Background(), subject)
	require.NoError(t, err)
	require.NoError(t, stored.Verify(context.Background(), fromLoaded), "the stored key must verify what a loading attestor signed")
	require.NoError(t, loaded.Verify(context.Background(), fromStored), "a loading attestor must verify what the stored key signed")
	require.Equal(t, fromStored.KeyID, fromLoaded.KeyID, "a loading attestor must sign under the stored key id")
}
