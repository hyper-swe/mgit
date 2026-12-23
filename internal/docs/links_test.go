package docs

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeLink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("links unavailable: %v", err)
	}
}

// TestGenerator_WritesNothingOutsideTheProject: the docs folder, or a file in
// it, can be a link that leads out of the project.
func TestGenerator_WritesNothingOutsideTheProject(t *testing.T) {
	rows := map[string]func(t *testing.T, project, outside string){
		"the_folder_is_a_link": func(t *testing.T, project, outside string) {
			makeLink(t, outside, filepath.Join(project, "docs"))
		},
		"a_file_is_a_link": func(t *testing.T, project, outside string) {
			require.NoError(t, os.Mkdir(filepath.Join(project, "docs"), 0o750))
			makeLink(t, filepath.Join(outside, "CLI_REFERENCE.md"), filepath.Join(project, "docs", "CLI_REFERENCE.md"))
		},
	}
	for name, prepare := range rows {
		t.Run(name, func(t *testing.T) {
			project, outside := t.TempDir(), t.TempDir()
			prepare(t, project, outside)

			_, err := NewGenerator(filepath.Join(project, "docs"), testRootCmd(), testMCPTools(), "1.0.0", fixedClock()).Generate(true)

			left, readErr := os.ReadDir(outside)
			require.NoError(t, readErr)
			assert.Empty(t, left, "nothing is written outside the project")
			require.Error(t, err)
			assert.Contains(t, err.Error(), "CLI_REFERENCE.md")
		})
	}
}

// TestGenerator_KeepsAFolderLinkInsideTheProject: docs may be a link to another
// folder of the project.
func TestGenerator_KeepsAFolderLinkInsideTheProject(t *testing.T) {
	project := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(project, "manual"), 0o750))
	makeLink(t, "manual", filepath.Join(project, "docs"))

	_, err := NewGenerator(filepath.Join(project, "docs"), testRootCmd(), testMCPTools(), "1.0.0", fixedClock()).Generate(true)

	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(project, "manual", "CLI_REFERENCE.md"))
}
