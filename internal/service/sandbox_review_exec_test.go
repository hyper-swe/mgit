package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// TestExec_ReviewGuestTask_RefusedByContract verifies that exec addressed to
// a review guest's task id says what is true: review guests take no exec
// (the attestation states additional_exec=false), not a bare "not found".
// The sentinel stays ErrSandboxNotFound, so the wire code is unchanged.
// Refs: FEAT-3.347.14
func TestExec_ReviewGuestTask_RefusedByContract(t *testing.T) {
	clk := &mutableClock{t: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)}
	svc := newLifecycleSvc(t, &fakeSandboxManager{}, &fakeEventAppender{}, clk)

	_, err := svc.Exec(context.Background(), "REVIEW-0123456789abcdef", model.ExecRequest{Command: []string{"true"}})
	require.ErrorIs(t, err, model.ErrSandboxNotFound)
	assert.Contains(t, err.Error(), "review guest", "the refusal names what the task is")
	assert.Contains(t, err.Error(), "no exec", "the refusal names the contract")
	assert.Contains(t, err.Error(), "additional_exec=false")
}

// TestExec_OrdinaryUnknownTask_StillPlainNotFound verifies the plain
// message is kept for every other unknown task.
func TestExec_OrdinaryUnknownTask_StillPlainNotFound(t *testing.T) {
	clk := &mutableClock{t: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)}
	svc := newLifecycleSvc(t, &fakeSandboxManager{}, &fakeEventAppender{}, clk)

	_, err := svc.Exec(context.Background(), "MGIT-1.2", model.ExecRequest{Command: []string{"true"}})
	require.ErrorIs(t, err, model.ErrSandboxNotFound)
	assert.NotContains(t, err.Error(), "review guest")
}
