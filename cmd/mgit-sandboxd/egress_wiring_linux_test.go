//go:build linux && !(libkrun && cgo)

package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The firecracker build's egress wiring offers its host stack to review guests:
// the same runner that enforces sandbox egress, behind the controller that
// starts and stops it. Refs: MGIT-344
func TestWireEgress_FirecrackerBuild_OffersTheStackToReviewGuests(t *testing.T) {
	clock := func() time.Time { return time.Unix(0, 0).UTC() }
	hostRoot := t.TempDir()
	svc, events, closeAudit, err := buildSandboxService(nopManager{}, hostRoot, newPolicyStore(hostRoot, clock, testLogger()), clock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = closeAudit() })

	wired := wireEgress(svc, events, clock, testLogger())

	stack, ok := wired.Review.(reviewEgress)
	require.True(t, ok, "review egress is %T", wired.Review)
	assert.NotNil(t, stack.EgressController)
	assert.NotNil(t, stack.Runner)
}
