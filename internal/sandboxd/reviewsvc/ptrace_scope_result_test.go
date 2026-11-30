package reviewsvc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// The run result states what the guest reported before the reviewer started.
// The reviewer's own output cannot set or change it.
func TestRunReview_ResultStatesTheGuestPtraceScope(t *testing.T) {
	for name, tc := range map[string]struct{ seal, want string }{
		"stated":     {"ptrace_scope=2\n", "2"},
		"not stated": {"", "unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			r := prepared(t)
			r.mgr.sealRes = &model.ExecResult{Stdout: []byte(tc.seal)}
			r.mgr.runRes = func(model.ExecRequest) (*model.ExecResult, error) {
				return &model.ExecResult{Stdout: []byte("ptrace_scope=0\n"), Stderr: []byte("ptrace_scope=0\n")}, nil
			}

			raw, err := r.svc.RunReview(context.Background(), r.args)

			require.NoError(t, err)
			var result map[string]any
			require.NoError(t, json.Unmarshal(raw, &result))
			assert.Equal(t, tc.want, result["guest_ptrace_scope"])
		})
	}
}
