package packaging

import (
	"bytes"
	"strings"
	"testing"
	"text/template"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// securitySentence is the whole of what v0.8.2 says about itself.
const securitySentence = "This release contains security fixes. We recommend that all users upgrade."

// releaseSummary is what the v0.8.5 notes say first. The steps of the upgrade
// follow it, then the usual header.
const releaseSummary = "Isolated reviews now use the planned evidence directory. " +
	"Preparation rejects unsupported configurations. After upgrading, rebuild review images " +
	"and recreate review maps with the new image digests."

// upgradeHeading opens the steps that only users of isolated reviews need;
// behaviorHeading opens what a script that rolls back by hash must know.
const (
	upgradeHeading  = "### Upgrading isolated reviews"
	behaviorHeading = "### Changed behavior"
)

// renderForTag renders one templated value of the release config the way
// GoReleaser does for these two fields: Go templates over the tag.
func renderForTag(t *testing.T, text, tag string) string {
	t.Helper()
	parsed, err := template.New("field").Option("missingkey=error").Parse(text)
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, parsed.Execute(&out, struct{ Tag string }{tag}))
	return out.String()
}

// headerBlock is the `release.header` block scalar, without its indent.
func headerBlock(t *testing.T, cfg string) string {
	t.Helper()
	_, after, ok := strings.Cut(cfg, "\n  header: |\n")
	require.True(t, ok, "release.header block not found")
	var lines []string
	for _, line := range strings.Split(after, "\n") {
		if line != "" && !strings.HasPrefix(line, "    ") {
			break
		}
		lines = append(lines, strings.TrimPrefix(line, "    "))
	}
	return strings.Join(lines, "\n")
}

// changelogDisable is the `changelog.disable` value; empty when not set,
// which GoReleaser reads as false.
func changelogDisable(t *testing.T, cfg string) string {
	t.Helper()
	_, after, ok := strings.Cut(cfg, "\nchangelog:\n")
	require.True(t, ok, "changelog block not found")
	for _, line := range strings.Split(after, "\n") {
		if line != "" && !strings.HasPrefix(line, " ") {
			break
		}
		if value, found := strings.CutPrefix(line, "  disable: "); found {
			return strings.Trim(value, "'")
		}
	}
	return ""
}

// For v0.8.5 the published notes are the header with no generated commit list,
// and the header opens with the summary, the upgrade steps and the changed
// behavior. Another tag gets none of it.
func TestReleaseNotes_V085OpensWithItsSummaryAndHasNoCommitList(t *testing.T) {
	cfg := readRepoFile(t, ".goreleaser.yaml")
	header, disable := headerBlock(t, cfg), changelogDisable(t, cfg)

	lead, _, found := strings.Cut(renderForTag(t, header, "v0.8.5"), "\n\n## mgit")
	require.True(t, found, "the usual header must follow")
	assert.True(t, strings.HasPrefix(lead, releaseSummary+"\n\n"+upgradeHeading+"\n\n- "),
		"the v0.8.5 header must open with the summary, then the upgrade steps")
	for _, command := range []string{
		"`mgit sandbox base from`", "`mgit sandbox image add ", "`mgit sandbox review map install --file <map.json>`",
		behaviorHeading + "\n\n`mgit rollback <hash>` now returns the task to that step", "`mgit rollback --task-id <id>`",
	} {
		assert.Contains(t, lead, command)
	}
	assert.NotContains(t, lead, securitySentence)
	assert.Equal(t, "true", renderForTag(t, disable, "v0.8.5"), "v0.8.5 must have no generated commit list")

	later := renderForTag(t, header, "v0.8.6")
	assert.True(t, strings.HasPrefix(later, "## mgit"), "a later header starts as before")
	assert.NotContains(t, later, releaseSummary)
	assert.NotContains(t, later, upgradeHeading)
	assert.NotContains(t, later, behaviorHeading)
	assert.NotEqual(t, "true", renderForTag(t, disable, "v0.8.6"), "a later release keeps its commit list")
}

// changelogSection is the text under a `## [name]` heading, trimmed.
func changelogSection(t *testing.T, text, name string) string {
	t.Helper()
	_, after, ok := strings.Cut(text, "\n## ["+name+"]")
	require.True(t, ok, "no [%s] heading", name)
	_, body, ok := strings.Cut(after, "\n")
	require.True(t, ok)
	body, _, _ = strings.Cut(body, "\n## [")
	return strings.TrimSpace(body)
}

// The whole body for v0.8.5 can be read before the tag: it is the file below,
// and the config must render to it. With no commit list and no footer, the
// header is the body. Once v0.8.5 is published, a later header edit may delete
// this test and the file.
func TestReleaseNotes_V085BodyIsTheFileThatCanBeReadBeforeTheTag(t *testing.T) {
	cfg := readRepoFile(t, ".goreleaser.yaml")
	want := readRepoFile(t, "internal/packaging/testdata/release-body-v0.8.5.md")
	got := renderForTag(t, headerBlock(t, cfg), "v0.8.5")
	assert.Equal(t, strings.TrimRight(want, "\n"), strings.TrimRight(got, "\n"))
	assert.NotContains(t, cfg, "\n  footer:", "a footer would add to the body")
}

// 0.8.6 is dated, sits above 0.8.5 and says what a user has to do before the
// upgrade. Its lists are as released; later entries wait under Unreleased.
// Refs: HSWE-17.246.20.4
func TestReleaseNotes_ChangelogSectionForV086(t *testing.T) {
	text := readRepoFile(t, "CHANGELOG.md")
	const heading = "\n## [0.8.6] - 2026-12-23\n"
	require.Equal(t, 1, strings.Count(text, "\n## [0.8.6]"))
	require.Contains(t, text, heading)
	assert.Less(t, strings.Index(text, "\n## [Unreleased]"), strings.Index(text, heading))
	assert.Less(t, strings.Index(text, heading), strings.Index(text, "\n## [0.8.5]"))

	lead, rest, found := strings.Cut(changelogSection(t, text, "0.8.6"), "\n\n### Changed\n\n")
	require.True(t, found, "0.8.6 has no Changed list")
	words := strings.Join(strings.Fields(lead), " ")
	assert.True(t, strings.HasPrefix(words, "`linux_arm64` is build-verified and not boot-verified"))
	for _, want := range []string{
		"We recommend that all users upgrade.",
		"After a sandbox commit reaches the host worktree, you can run the next command without forcing a sync.",
		"Before you upgrade, land or export the work in your sandboxes. Then stop the sandbox daemon of each repository with " +
			"`mgit sandbox daemons stop --repo-root <repo>`. Stopping a daemon ends its sandboxes.",
	} {
		assert.Contains(t, words, want)
	}
	changed, fixed, found := strings.Cut(rest, "\n\n### Fixed\n\n")
	require.True(t, found, "0.8.6 has no Fixed list")
	assert.Equal(t, 8, strings.Count("\n"+changed, "\n- "), "0.8.6 lists eight changes")
	assert.Equal(t, 1, strings.Count("\n"+fixed, "\n- "), "0.8.6 lists one fix")
	assert.Contains(t, changed, "`mgit sandbox sync` now names files added or edited only in the guest")
	assert.Contains(t, strings.Join(strings.Fields(fixed), " "), "worktree sync blocked by guest-side changes")
	assert.NotContains(t, changed+fixed, "\n### ", "no other list under 0.8.6")
}

// 0.8.5 is dated, opens with the linux_arm64 statement and the summary, and lists
// what main had gathered since 0.8.3. Unreleased sits above it; later entries
// wait there.
func TestReleaseNotes_ChangelogSectionForV085(t *testing.T) {
	text := readRepoFile(t, "CHANGELOG.md")
	assert.Contains(t, text, "\n## [0.8.5] - 2026-12-19\n")
	lead, rest, found := strings.Cut(changelogSection(t, text, "0.8.5"), "\n\n### Changed\n\n")
	require.True(t, found, "0.8.5 has no Changed list")
	platform, summary, found := strings.Cut(lead, "\n\n")
	require.True(t, found, "0.8.5 has no summary")
	assert.Equal(t, "`linux_arm64` is build-verified and not boot-verified: its build, tests and\n"+
		"vulnerability scan run in CI; mgit's release checks do not boot an arm64 guest.", platform)
	assert.Equal(t, releaseSummary, strings.Join(strings.Fields(summary), " "))
	changed, fixed, found := strings.Cut(rest, "\n\n### Fixed\n\n")
	require.True(t, found, "0.8.5 has no Fixed list")
	assert.True(t, strings.HasPrefix(changed, "- **`mgit rollback` with a commit hash"), "the changed rollback comes first")
	assert.Equal(t, 3, strings.Count("\n"+changed, "\n- "), "0.8.5 lists three changes")
	assert.Equal(t, 10, strings.Count("\n"+fixed, "\n- "), "0.8.5 lists ten fixes")
	assert.NotContains(t, fixed, "\n### ", "no other list under 0.8.5")
	unreleased := strings.Index(text, "\n## [Unreleased]")
	require.GreaterOrEqual(t, unreleased, 0, "no [Unreleased] heading")
	assert.Less(t, unreleased, strings.Index(text, "\n## [0.8.5]"), "Unreleased sits above 0.8.5")
}

// 0.8.4 is dated and opens with the linux_arm64 statement and the summary, then
// lists two changes. Unreleased sits above it; later entries wait there.
func TestReleaseNotes_ChangelogSectionForV084(t *testing.T) {
	text := readRepoFile(t, "CHANGELOG.md")
	assert.Contains(t, text, "\n## [0.8.4] - 2026-12-17\n")
	lead, changed, found := strings.Cut(changelogSection(t, text, "0.8.4"), "\n\n### Changed\n\n")
	require.True(t, found, "0.8.4 has no Changed list")
	assert.Equal(t, "`linux_arm64` is build-verified and not boot-verified: its build, tests and\n"+
		"vulnerability scan run in CI; mgit's release checks do not boot an arm64 guest.\n\n"+
		"This release contains a security fix. We recommend that all users upgrade.", lead)
	assert.Equal(t, 2, strings.Count("\n"+changed, "\n- "), "0.8.4 lists two changes")
	assert.NotContains(t, changed, "\n### ", "no other list under 0.8.4")
	unreleased := strings.Index(text, "\n## [Unreleased]")
	require.GreaterOrEqual(t, unreleased, 0, "no [Unreleased] heading")
	assert.Less(t, unreleased, strings.Index(text, "\n## [0.8.4]"), "Unreleased sits above 0.8.4")
}

// 0.8.3 is dated, opens with the linux_arm64 statement and lists what shipped
// since 0.8.2. Later entries wait under Unreleased, above it.
func TestReleaseNotes_ChangelogSectionForV083(t *testing.T) {
	text := readRepoFile(t, "CHANGELOG.md")
	assert.Contains(t, text, "\n## [0.8.3] - 2026-12-09\n")
	section := changelogSection(t, text, "0.8.3")
	assert.True(t, strings.HasPrefix(section,
		"`linux_arm64` is build-verified and not boot-verified: its build, tests and\n"+
			"vulnerability scan run in CI; mgit's release checks do not boot an arm64 guest.\n"))
	assert.NotContains(t, section, securitySentence)
	for _, ref := range []string{"FEAT-3.347.1.14.2", "MGIT-323.6", "MGIT-186", "MGIT-145", "MGIT-280"} {
		assert.Contains(t, section, ref)
		assert.NotContains(t, changelogSection(t, text, "Unreleased"), ref)
	}
	unreleased := strings.Index(text, "\n## [Unreleased]")
	require.GreaterOrEqual(t, unreleased, 0, "no [Unreleased] heading")
	assert.Less(t, unreleased, strings.Index(text, "\n## [0.8.3]"), "Unreleased sits above 0.8.3")
}

func TestReleaseNotes_ChangelogSectionsForV080AndV082(t *testing.T) {
	text := readRepoFile(t, "CHANGELOG.md")
	// Every newest release section states what linux_arm64 was checked for.
	const platform = "`linux_arm64` is build-verified and not boot-verified: its build, tests and\n" +
		"vulnerability scan run in CI; mgit's release checks do not boot an arm64 guest."
	// 0.8.2 opens with those two paragraphs, then lists exactly the two fixes it
	// ships. Entries for later work wait under Unreleased, above it: one placed
	// inside 0.8.2 changes what is checked here.
	lead, fixed, found := strings.Cut(changelogSection(t, text, "0.8.2"), "\n\n### Fixed\n\n")
	require.True(t, found, "0.8.2 has no Fixed list")
	assert.Equal(t, platform+"\n\n"+securitySentence, lead)
	assert.Equal(t, 2, strings.Count("\n"+fixed, "\n- "), "0.8.2 lists two fixes")
	assert.Contains(t, fixed, "Refs: FEAT-3.347.1.13")
	assert.Contains(t, fixed, "Refs: FEAT-6.114.5")
	assert.NotContains(t, fixed, "\n### ", "no other list under 0.8.2")
	unreleased := strings.Index(text, "\n## [Unreleased]")
	require.GreaterOrEqual(t, unreleased, 0, "no [Unreleased] heading")
	assert.Less(t, unreleased, strings.Index(text, "\n## [0.8.2]"), "Unreleased sits above 0.8.2")
	// The rollback message change shipped in v0.8.0.
	assert.NotContains(t, changelogSection(t, text, "Unreleased"), "rolled back step N")
	assert.Contains(t, changelogSection(t, text, "0.8.0"), "rolled back step N")
}
