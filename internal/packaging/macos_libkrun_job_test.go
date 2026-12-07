package packaging

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The macOS libkrun job runs the tagged path and then the whole untagged
// suite. A step name that mentions only the tagged path sends the reader of a
// red run to the wrong tests, and a job with no bound of its own can hold a
// macOS runner for the six-hour default when a test or a download hangs.
// Refs: FEAT-3.347.1.18.1
func TestMacOSLibkrunJob_TheStepNamesBothSuitesAndTheJobIsBounded(t *testing.T) {
	job := jobBlock(t, readRepoFile(t, filepath.Join(".github", "workflows", "ci.yml")), "libkrun")

	var name string
	for _, line := range strings.Split(job, "\n") {
		if step, ok := strings.CutPrefix(strings.TrimSpace(line), "- name: "); ok {
			if strings.Contains(stepBlock(t, job, "- name: "+step), "go test ./... -count=1") {
				name = step
			}
		}
	}
	require.NotEmpty(t, name, "a named step runs the whole untagged suite")
	assert.Contains(t, name, "tagged path", "the name says the tagged path is tested here")
	assert.Contains(t, name, "full suite", "and that the whole suite is too")

	m := regexp.MustCompile(`(?m)^    timeout-minutes: (\d+)\s*$`).FindStringSubmatch(job)
	require.NotNil(t, m, "the job states its own bound")
	minutes, err := strconv.Atoi(m[1])
	require.NoError(t, err)
	// The libkrun install allows three attempts of 900 s each; a bound under
	// that would end the job while the retry is still doing its work.
	assert.Greater(t, minutes, 45, "room for the install retries")
	assert.LessOrEqual(t, minutes, 90, "far below the six-hour default")
}
