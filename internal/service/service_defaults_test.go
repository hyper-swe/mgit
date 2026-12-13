package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/store/lock"
)

func TestClampLockTimeout_KeepsTheConfiguredWaitWithinBounds(t *testing.T) {
	cases := []struct {
		name    string
		seconds int
		want    time.Duration
	}{
		{"unset", 0, lock.DefaultTimeout},
		{"negative", -1, lock.DefaultTimeout},
		{"in range", 5, 5 * time.Second},
		{"at the limit", int(MaxLockTimeout / time.Second), MaxLockTimeout},
		{"over the limit", int(MaxLockTimeout/time.Second) + 1, MaxLockTimeout},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, clampLockTimeout(tc.seconds))
		})
	}
}

func TestCoerceScalar_OffersTheTypesAStringCanStandFor(t *testing.T) {
	assert.Equal(t, []any{true}, coerceScalar("true"))
	assert.Equal(t, []any{true, float64(1)}, coerceScalar("1"))
	assert.Equal(t, []any{float64(2.5)}, coerceScalar("2.5"))
	assert.Empty(t, coerceScalar("main"))
	assert.Empty(t, coerceScalar(7), "only a string is coerced")
}

func TestDefaultLandLimits_AreTheDocumentedBounds(t *testing.T) {
	got := DefaultLandLimits()
	assert.Equal(t, 4, got.MaxConcurrentLands)
	assert.EqualValues(t, int64(4)<<30, got.MaxPoolBytes)
}

func TestCommitService_CommitDelivery_AnUnknownCommitHasNoLabel(t *testing.T) {
	env := setupTestEnv(t)

	got, err := env.commit.CommitDelivery(context.Background(), "0000000000000000000000000000000000000000")

	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestSandboxService_ExecIdentity_ReturnsACopyOfWhatWasSet(t *testing.T) {
	s := &SandboxService{}
	assert.Nil(t, s.ExecIdentity(), "nothing wired")

	want := model.GuestIdentity{UID: 1000, GID: 1000, Name: "agent", Home: "/home/agent"}
	s.SetExecIdentity(want)
	got := s.ExecIdentity()
	require.NotNil(t, got)
	assert.Equal(t, want, *got)

	got.UID = 0
	assert.Equal(t, want, *s.ExecIdentity(), "a caller cannot change the wired identity")
}

func TestSandboxService_DecideExecIdentity_TheDaemonChoosesWhoRuns(t *testing.T) {
	ctx := context.Background()
	root := model.RootIdentity()
	s := &SandboxService{}

	_, err := s.decideExecIdentity(ctx, nil, model.ExecRequest{RunAs: &root})
	var refused *model.ValidationError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "run_as", refused.Field)

	plain, err := s.decideExecIdentity(ctx, nil, model.ExecRequest{})
	require.NoError(t, err)
	assert.Nil(t, plain.RunAs, "the guest default applies when nothing is wired")

	agent := model.GuestIdentity{UID: 1000, GID: 1000, Name: "agent", Home: "/home/agent"}
	s.SetExecIdentity(agent)
	wired, err := s.decideExecIdentity(ctx, nil, model.ExecRequest{})
	require.NoError(t, err)
	require.NotNil(t, wired.RunAs)
	assert.Equal(t, agent, *wired.RunAs)
}
