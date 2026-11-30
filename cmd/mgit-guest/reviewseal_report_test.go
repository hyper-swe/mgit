package main

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The guest states its ptrace_scope only for a seal that took, before any
// reviewer has been started.
func TestSealAndReport_StatesTheScopeOnlyAfterASeal(t *testing.T) {
	scope := func() string { return "1" }

	var sealed bytes.Buffer
	assert.Equal(t, 0, sealAndReport(0, &sealed, scope))
	assert.Equal(t, "ptrace_scope=1\n", sealed.String())

	for _, code := range []int{1, 2} {
		var refused bytes.Buffer
		assert.Equal(t, code, sealAndReport(code, &refused, scope))
		assert.Empty(t, refused.String(), "code %d", code)
	}
}
