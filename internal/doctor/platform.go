package doctor

import "context"

// PlatformUnavailableCheck stands in for a sandbox row on a platform with no
// sandbox backend. It probes nothing: the row is not checked, never a pass,
// and offers no remedy because there is nothing to install. Refs: HSWE-17.58.2
type PlatformUnavailableCheck struct {
	// Row is the name of the check it stands in for.
	Row string
	// Incident is that check's incident.
	Incident string
	// Refusal is why the platform cannot run the sandbox.
	Refusal error
}

// Name implements Check.
func (c PlatformUnavailableCheck) Name() string { return c.Row }

// Run implements Check.
func (c PlatformUnavailableCheck) Run(context.Context) Result {
	return Result{
		Name:     c.Row,
		Incident: c.Incident,
		Status:   StatusNotChecked,
		Summary:  "the sandbox is not available on Windows yet",
		Reason:   c.Refusal.Error(),
	}
}
