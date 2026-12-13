package doctor

import (
	"context"
	"fmt"
)

// SandboxBlockCheck reports a generated sandbox block left in a worktree that
// no sandbox is bound to. The block in AGENTS.md or CLAUDE.md tells an agent
// that its shell runs in a microVM; with no sandbox there, its commands run on
// the host instead. The row differs rather than fails, so a leftover block does
// not change the exit code of a script that runs doctor. Refs: HSWE-47.8.1
type SandboxBlockCheck struct {
	// Stale returns the files that hold such a block.
	Stale func(ctx context.Context) ([]string, error)
}

// Name implements Check.
func (SandboxBlockCheck) Name() string { return "worktree/sandbox-block" }

// Run implements Check.
func (c SandboxBlockCheck) Run(ctx context.Context) Result {
	r := Result{Name: c.Name(), Incident: "HSWE-47.8"}
	stale, err := c.Stale(ctx)
	if err != nil {
		r.Status, r.Reason = StatusNotChecked, err.Error()
		r.Summary = "could not tell whether every sandbox block has its sandbox"
		return r
	}
	if len(stale) == 0 {
		r.Status = StatusOK
		r.Summary = "no sandbox block is left without its sandbox"
		return r
	}
	r.Status = StatusDiffers
	r.Summary = fmt.Sprintf("%d file(s) say the shell runs in a sandbox where none is bound, starting with %s",
		len(stale), stale[0])
	r.Remedy = "delete the generated block, from its begin marker to its end marker, " +
		"or launch a sandbox for that worktree again"
	return r
}
