package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A delivery count that cannot be read is an error, not "all delivered".
// Refs: MGIT-323.6
func TestDeliveryNote_AnUnreadableLedgerIsAnError(t *testing.T) {
	env := setupTestEnv(t)
	require.NoError(t, env.idx.Close())

	note, err := NewVerifyService(env.cs, env.idx).DeliveryNote(context.Background(), "LBL-1")

	require.ErrorContains(t, err, "verify task LBL-1")
	assert.Empty(t, note)
}
