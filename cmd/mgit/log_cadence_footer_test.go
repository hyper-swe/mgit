package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
)

// Every footer says where the verdicts are explained, and a refusal also says
// what would let the run be measured. The reason list comes from the model, so
// a new reason without advice fails here. Refs: MGIT-110.1
func TestPrintCadence_EveryReason_SaysWhatWouldMeasureAndWhereToRead(t *testing.T) {
	advice := map[string]string{
		model.CadenceReasonNoDenominator:          "mgit work",
		model.CadenceReasonCommitsPrecedeWorktree: "before its first commit",
		model.CadenceReasonRunTooLong:             "its own task",
		model.CadenceReasonRunTooShort:            "lasts at least " + model.CadenceMinRun.String(),
	}
	for _, reason := range model.CadenceReasons() {
		t.Run(reason, func(t *testing.T) {
			want, ok := advice[reason]
			require.True(t, ok, "no expected advice for reason %s", reason)
			var out bytes.Buffer

			printCadence(&out, &model.CadenceEvidence{
				Verdict: model.CadenceInsufficientEvidence, Reason: reason, Summary: "summary",
			})

			head := "\ncadence: " + model.CadenceInsufficientEvidence + " (" + reason + ")\n"
			assert.True(t, strings.HasPrefix(out.String(), head), "tokens must lead: %q", out.String())
			assert.Contains(t, out.String(), "to measure")
			assert.Contains(t, out.String(), want)
			assert.Contains(t, out.String(), "mgit log --help")
		})
	}
}

func TestPrintCadence_MeasuredVerdict_PointsToHelpWithoutAdvice(t *testing.T) {
	var out bytes.Buffer

	printCadence(&out, &model.CadenceEvidence{Verdict: model.CadenceSpreadAcrossRun, Summary: "summary"})

	assert.Contains(t, out.String(), "mgit log --help")
	assert.NotContains(t, out.String(), "to measure")
}
