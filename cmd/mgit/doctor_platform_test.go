package main

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/doctor"
)

// Windows ships no sandbox daemon, so doctor's sandbox rows say the sandbox is
// unavailable there instead of asking for a daemon that does not exist.
// Refs: HSWE-17.58.2
func TestDoctor_OnWindows_SandboxRowsSayUnavailable(t *testing.T) {
	doctorRepo(t)
	prev := sandboxHostOS
	sandboxHostOS = "windows"
	t.Cleanup(func() { sandboxHostOS = prev })

	out, err := runDoctor(t, unreachable(errors.New("no daemon")), "--json")
	require.NoError(t, err, "an unavailable sandbox must not fail the gate")

	var report struct {
		Checks []doctor.Result `json:"checks"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &report))
	rows := map[string]doctor.Result{}
	for _, r := range report.Checks {
		rows[r.Name] = r
	}

	for name, incident := range map[string]string{
		"guest/localhost":     "MGIT-159",
		"base/currency":       "MGIT-174",
		"base/release":        "MGIT-219",
		"daemon/response-cap": "MGIT-160",
		"guest/sync-verify":   "MGIT-192",
		"guest/delivery":      "MGIT-164",
		"daemon/loads":        "MGIT-206",
		"daemon/vmm":          "MGIT-229",
		"base/boots":          "MGIT-230.4",
	} {
		r, ok := rows[name]
		require.True(t, ok, "row %s is missing", name)
		assert.Equal(t, doctor.StatusNotChecked, r.Status, name)
		assert.Contains(t, r.Summary, "not available on Windows yet", name)
		assert.Contains(t, r.Reason, "not available on Windows yet", name)
		assert.NotContains(t, r.Summary+r.Reason+r.Remedy, "install", name)
		assert.Equal(t, incident, r.Incident, name)
	}
}
