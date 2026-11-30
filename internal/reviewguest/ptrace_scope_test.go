package reviewguest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// The value comes from the seal's output. A guest that says nothing, such as
// one built before the seal stated it, is "unknown" and still runs.
func TestProvision_KeepsThePtraceScopeTheSealStated(t *testing.T) {
	for name, tc := range map[string]struct{ out, want string }{
		"stated":     {"ptrace_scope=1\n", "1"},
		"zero":       {"ptrace_scope=0\n", "0"},
		"not stated": {"", "unknown"},
		"malformed":  {"ptrace_scope=one\n", "unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			m := &fakeMgr{backend: model.BackendKVM, res: &model.ExecResult{Stdout: []byte(tc.out)}}

			g, err := Provision(context.Background(), m, spec(t))

			require.NoError(t, err)
			assert.Equal(t, tc.want, g.PtraceScope())
		})
	}
}
