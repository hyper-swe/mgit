package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Rolling back the first task after an in-place init undoes that task's edit
// and nothing else: every file the project already had stays, including work
// git never saw. No status call comes between the steps, because status can
// itself record a base. Refs: MGIT-330
func TestRollbackFirstTaskAfterInitKeepsExistingFiles(t *testing.T) {
	cases := []struct {
		name string
		// before changes the committed checkout ahead of mgit init and
		// returns the files it changed, with the content they must keep.
		before map[string]string
	}{
		{name: "committed files only"},
		{name: "with an uncommitted edit", before: map[string]string{"README.md": "uncommitted\n"}},
		{name: "with an untracked file", before: map[string]string{"notes/todo.txt": "untracked\n"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			want := existingTree(t, dir)
			runGit(t, dir, "init", "-q", "-b", "main")
			runGit(t, dir, "add", "-A")
			runGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "base")
			for rel, body := range tc.before {
				p := filepath.Join(dir, rel)
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
				require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
				want[rel] = body
			}
			want["build/out.bin"] = "ignored\n"
			t.Chdir(dir)

			require.NoError(t, runCLI(t, "init"))
			edited := filepath.Join(dir, "main.go")
			require.NoError(t, os.WriteFile(edited, []byte("package main\n// task edit\n"), 0o600))
			require.NoError(t, runCLI(t, "commit", "-a", "--task-id=PROJ-1", "-m", "edit main.go"))
			require.NoError(t, runCLI(t, "rollback", "--task-id=PROJ-1"))

			for rel, body := range want {
				got, err := os.ReadFile(filepath.Join(dir, rel)) //nolint:gosec // test fixture path
				if assert.NoError(t, err, "%s must still be there", rel) {
					assert.Equal(t, body, string(got), "content of %s", rel)
				}
			}
		})
	}
}
