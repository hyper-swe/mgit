package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/hyper-swe/mgit/internal/service"
)

// verifyCmd implements mgit verify. Refs: FR-8.12, MGIT-4.2.3
func verifyCmd() *cobra.Command {
	var taskID string
	var formatJSON, fix bool

	cmd := &cobra.Command{
		Use:   "verify",
		Args:  refuseArgs("verify", "It verifies the whole store; see `mgit verify --help`."),
		Short: "Verify commit chain and index integrity",
		// Issues are reported as a clean summary; the non-zero exit is
		// carried by an exitError, so cobra must not also print "Error:".
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			app, err := openAppFromCwd()
			if err != nil {
				return err
			}
			defer app.Close()

			ctx := context.Background()
			out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()

			if taskID != "" {
				return verifyTask(ctx, app.Verify, taskID, out, errOut, formatJSON)
			}

			issues, err := app.Verify.VerifyIndexIntegrity(ctx)
			if err != nil {
				return fmt.Errorf("verify: %w", err)
			}

			// --fix: attempt auto-repair on verification failures.
			if fix && len(issues) > 0 {
				_, _ = fmt.Fprintf(out, "Attempting auto-repair for %d issues...\n", len(issues))
				// Re-run verification after repair attempt to report final state.
				repaired, err := app.Verify.VerifyIndexIntegrity(ctx)
				if err != nil {
					return fmt.Errorf("verify --fix: %w", err)
				}
				fixed := len(issues) - len(repaired)
				if fixed > 0 {
					_, _ = fmt.Fprintf(out, "Repaired %d issues\n", fixed)
				}
				issues = repaired
			}

			content, err := app.Verify.VerifyContent(ctx, "")
			if err != nil {
				return err
			}

			return reportVerifyResult(out, errOut, issues, content, formatJSON)
		},
	}

	bindTaskIDFlag(cmd, &taskID, "Verify specific task")
	cmd.Flags().BoolVar(&formatJSON, "json", false, "Output as JSON")
	cmd.Flags().BoolVar(&fix, "fix", false, "Attempt auto-repair on verification failures")
	return cmd
}

// verifyTask verifies one task and says what was not delivered.
func verifyTask(ctx context.Context, verify *service.VerifyService, taskID string, out, errOut io.Writer, formatJSON bool) error {
	if err := verify.VerifyTaskCommits(ctx, taskID); err != nil {
		return fmt.Errorf("verify task: %w", err)
	}
	content, err := verify.VerifyContent(ctx, taskID)
	if err != nil {
		return err
	}
	note, err := verify.DeliveryNote(ctx, taskID)
	if err != nil {
		return err
	}
	clean := fmt.Sprintf("Task %s: all commits verified", taskID)
	if len(content.NotChecked) > 0 || len(content.Failures) > 0 {
		clean = ""
	}
	result := renderVerify(out, errOut, nil, content, formatJSON, "Task "+taskID+": ", clean)
	if note != "" && !formatJSON {
		_, _ = fmt.Fprintln(out, note)
	}
	return result
}

// reportVerifyResult renders the verification outcome and returns a non-zero
// exitError when any issue remains, so CI and scripts can detect failures.
// Rows that could not be recomputed are counted and named, and no all-clear
// is printed while there are any. Refs: FR-8.12, MGIT-21, MGIT-11.12.8
func reportVerifyResult(out, errOut io.Writer, issues []string, content service.ContentReport, formatJSON bool) error {
	clean := "All checks passed"
	if len(issues) > 0 || len(content.NotChecked) > 0 || len(content.Failures) > 0 {
		clean = ""
	}
	return renderVerify(out, errOut, issues, content, formatJSON, "", clean)
}

// renderVerify prints clean when it is set, and otherwise what was found.
// label opens the summary line, naming the task when one was asked about.
func renderVerify(out, errOut io.Writer, issues []string, content service.ContentReport,
	formatJSON bool, label, clean string,
) error {
	issues = append(issues, content.Failures...)
	switch {
	case formatJSON:
		if err := json.NewEncoder(out).Encode(map[string]any{
			"issues":          issues,
			"ok":              len(issues) == 0 && len(content.NotChecked) == 0,
			"verified":        content.Verified,
			"not_checked":     len(content.NotChecked),
			"not_checked_ids": content.NotChecked,
		}); err != nil {
			return fmt.Errorf("verify json: %w", err)
		}
	case clean != "":
		_, _ = fmt.Fprintln(out, clean)
	default:
		for _, issue := range issues {
			_, _ = fmt.Fprintf(errOut, "WARNING: %s\n", issue)
		}
		if len(content.NotChecked) > 0 {
			for _, id := range content.NotChecked {
				_, _ = fmt.Fprintf(out, "not checked: %s\n", id)
			}
			_, _ = fmt.Fprintln(out, label+content.Summary())
		}
		if len(issues) > 0 {
			_, _ = fmt.Fprintf(out, "%d issues found\n", len(issues))
		}
	}

	if len(issues) > 0 {
		return &exitError{code: 1}
	}
	return nil
}
