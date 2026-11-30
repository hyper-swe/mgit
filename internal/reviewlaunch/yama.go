package reviewlaunch

import (
	"os"
	"strings"
)

// YamaScope reports the kernel's ptrace_scope as text, or "unknown" when the
// file is absent or unreadable. A receipt records it: the supervisor is also
// protected by being non-dumpable, but the scope is part of what a reader
// needs to judge the isolation.
func YamaScope() string {
	raw, err := os.ReadFile("/proc/sys/kernel/yama/ptrace_scope")
	if err != nil {
		return "unknown"
	}
	if v := strings.TrimSpace(string(raw)); v != "" {
		return v
	}
	return "unknown"
}

// ptraceScopeKey starts the line a guest states its ptrace_scope with.
const ptraceScopeKey = "ptrace_scope="

// PtraceScopeLine is the one line a guest states its ptrace_scope with.
func PtraceScopeLine(scope string) string { return ptraceScopeKey + scope + "\n" }

// ParsePtraceScope reads that line back on the host. It accepts one of the
// kernel's four values in exactly that form; anything else, including no
// output at all, is "unknown".
func ParsePtraceScope(out []byte) string {
	for _, v := range []string{"0", "1", "2", "3"} {
		if string(out) == PtraceScopeLine(v) {
			return v
		}
	}
	return "unknown"
}
