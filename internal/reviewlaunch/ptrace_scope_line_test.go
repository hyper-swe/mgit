package reviewlaunch

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The line crosses from the guest to the host, so the host takes one of the
// kernel's four values in exactly that form and nothing else.
func TestParsePtraceScope(t *testing.T) {
	for _, v := range []string{"0", "1", "2", "3"} {
		assert.Equal(t, v, ParsePtraceScope([]byte(PtraceScopeLine(v))), "value %s", v)
	}
	for name, out := range map[string]string{
		"nothing":                "",
		"the guest said unknown": PtraceScopeLine("unknown"),
		"out of range":           PtraceScopeLine("4"),
		"two digits":             PtraceScopeLine("10"),
		"not a number":           PtraceScopeLine("off"),
		"no newline":             "ptrace_scope=1",
		"two lines":              "ptrace_scope=1\nptrace_scope=0\n",
		"text before":            "note\nptrace_scope=1\n",
		"text after":             "ptrace_scope=1\nnote",
		"another name":           "scope=1\n",
	} {
		assert.Equal(t, "unknown", ParsePtraceScope([]byte(out)), name)
	}
}
