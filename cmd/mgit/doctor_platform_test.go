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
// unavailable there instead of asking for a daemon that does not exist. Every
// row of the report is walked: a row is either unavailable or named below as
// one that needs no sandbox, so a new row cannot be missed. Refs: HSWE-17.58.2
func TestDoctor_OnWindows_SandboxRowsSayUnavailable(t *testing.T) {
	doctorRepo(t)
	prev := sandboxHostOS
	t.Cleanup(func() { sandboxHostOS = prev })

	rows := func(goos string) []doctor.Result {
		sandboxHostOS = goos
		out, err := runDoctor(t, unreachable(errors.New("no daemon")), "--json")
		require.NoError(t, err, "an unavailable sandbox must not fail the gate")
		var report struct {
			Checks []doctor.Result `json:"checks"`
		}
		require.NoError(t, json.Unmarshal([]byte(out), &report))
		return report.Checks
	}

	incidents := map[string]string{}
	for _, r := range rows("linux") {
		incidents[r.Name] = r.Incident
	}
	noSandboxNeeded := map[string]bool{
		"tree/nested-git":            true,
		"host/kvm":                   true,
		"daemons/host":               true,
		"daemons/one-per-repository": true,
	}

	windows := rows("windows")
	require.Len(t, windows, len(incidents), "Windows reports the same rows")
	for _, r := range windows {
		text := r.Summary + " " + r.Reason + " " + r.Remedy
		assert.NotContains(t, text, "sandboxd", r.Name)
		assert.NotContains(t, text, "starts one", r.Name)
		assert.Equal(t, incidents[r.Name], r.Incident, r.Name)
		if noSandboxNeeded[r.Name] {
			continue
		}
		assert.Equal(t, doctor.StatusNotChecked, r.Status, r.Name)
		assert.Contains(t, r.Summary, "not available on Windows yet", r.Name)
		assert.Contains(t, r.Reason, "not available on Windows yet", r.Name)
	}
}
