package main

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The guest states its ptrace_scope only for a seal that took, before any
// reviewer has been started.
func TestSealAndReport_StatesTheScopeOnlyAfterASeal(t *testing.T) {
	// two values, so that a fixed one cannot pass
	for _, value := range []string{"0", "2"} {
		var sealed bytes.Buffer
		assert.Equal(t, 0, sealAndReport(0, &sealed, func() string { return value }))
		assert.Equal(t, "ptrace_scope="+value+"\n", sealed.String())
	}

	scope := func() string { return "2" }
	for _, code := range []int{1, 2} {
		var refused bytes.Buffer
		assert.Equal(t, code, sealAndReport(code, &refused, scope))
		assert.Empty(t, refused.String(), "code %d", code)
	}
}
