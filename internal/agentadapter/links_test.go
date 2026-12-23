package agentadapter

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fileWriters are the functions that write one of mgit's files into a worktree.
var fileWriters = []struct {
	name, file string
	write      func(worktree string) error
}{
	{"claude_md", ClaudeMdFile, func(wt string) error { return UpsertClaudeMd(wt, SandboxEnv{WorktreePath: wt}) }},
	{"agents_md", AgentsMdFile, func(wt string) error { return UpsertAgentsMd(wt, SandboxEnv{WorktreePath: wt}) }},
	{"claude_settings", ClaudeSettingsFile, func(wt string) error { return WriteClaudeSettings(wt, "mgit hook") }},
	{"codex_hooks", CodexHooksFile, func(wt string) error { return WriteCodexHooks(wt, "mgit hook") }},
	{"cursor_hooks", CursorHooksFile, func(wt string) error { return WriteCursorHooks(wt, "mgit hook") }},
	{"cursor_rule", CursorRuleFile, func(wt string) error { return WriteCursorAdapter(wt, "mgit") }},
	{"envrc", EnvrcFile, func(wt string) error { return WriteGenericAdapter(wt, "mgit") }},
}

// before is valid for every writer: an empty settings document, or plain text.
const before = "{}\n"

func makeFile(t *testing.T, path, text string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

func makeLink(t *testing.T, target, path string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	if err := os.Symlink(filepath.FromSlash(target), path); err != nil {
		t.Skipf("links unavailable: %v", err)
	}
}

// content returns every file below dir with its text.
func content(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path) //nolint:gosec // a t.TempDir path this test wrote
		files[path] = string(data)
		return err
	}))
	return files
}

// TestWriters_WriteNothingOutsideTheWorktree: a tree can hold a link where mgit
// keeps a file or a folder of its own. mgit writes only inside the worktree, and
// not into the repository or the mgit store either.
func TestWriters_WriteNothingOutsideTheWorktree(t *testing.T) {
	links := []struct {
		name string
		// make puts the link in place; outside is a folder beside the worktree
		// that holds "file".
		make func(t *testing.T, worktree, outside, file string)
	}{
		{"file_link", func(t *testing.T, wt, outside, file string) {
			makeLink(t, filepath.Join(outside, "file"), filepath.Join(wt, file))
		}},
		{"relative_file_link", func(t *testing.T, wt, outside, file string) {
			rel, err := filepath.Rel(filepath.Dir(filepath.Join(wt, file)), filepath.Join(outside, "file"))
			require.NoError(t, err)
			makeLink(t, rel, filepath.Join(wt, file))
		}},
		{"file_link_to_a_missing_file", func(t *testing.T, wt, outside, file string) {
			makeLink(t, filepath.Join(outside, "new"), filepath.Join(wt, file))
		}},
		{"file_link_to_a_link", func(t *testing.T, wt, outside, file string) {
			makeLink(t, filepath.Join(outside, "file"), filepath.Join(wt, "step"))
			rel, err := filepath.Rel(filepath.Dir(filepath.Join(wt, file)), filepath.Join(wt, "step"))
			require.NoError(t, err)
			makeLink(t, rel, filepath.Join(wt, file))
		}},
		{"folder_link", func(t *testing.T, wt, outside, file string) {
			if filepath.Dir(file) == "." {
				t.Skip("this file is not in a folder")
			}
			makeFile(t, filepath.Join(outside, filepath.Base(file)), before)
			makeLink(t, outside, filepath.Join(wt, filepath.Dir(file)))
		}},
		{"file_link_into_the_repository", func(t *testing.T, wt, _, file string) {
			makeFile(t, filepath.Join(wt, ".git", "config"), before)
			rel, err := filepath.Rel(filepath.Dir(filepath.Join(wt, file)), filepath.Join(wt, ".git", "config"))
			require.NoError(t, err)
			makeLink(t, rel, filepath.Join(wt, file))
		}},
		{"file_link_into_the_store", func(t *testing.T, wt, _, file string) {
			makeFile(t, filepath.Join(wt, ".mgit", "config.json"), before)
			rel, err := filepath.Rel(filepath.Dir(filepath.Join(wt, file)), filepath.Join(wt, ".mgit", "config.json"))
			require.NoError(t, err)
			makeLink(t, rel, filepath.Join(wt, file))
		}},
	}
	for _, w := range fileWriters {
		for _, l := range links {
			t.Run(w.name+"/"+l.name, func(t *testing.T) {
				top := t.TempDir()
				wt, outside := filepath.Join(top, "wt"), filepath.Join(top, "outside")
				require.NoError(t, os.Mkdir(wt, 0o750))
				makeFile(t, filepath.Join(outside, "file"), before)
				l.make(t, wt, outside, filepath.FromSlash(w.file))
				kept := content(t, outside)

				err := w.write(wt)

				assert.Equal(t, kept, content(t, outside), "nothing outside the worktree changed")
				for _, own := range []string{".git/config", ".mgit/config.json"} {
					if data, err := os.ReadFile(filepath.Join(wt, own)); err == nil { //nolint:gosec // a t.TempDir path this test wrote
						assert.Equal(t, before, string(data), own)
					}
				}
				require.Error(t, err, "the refusal is reported")
				assert.Contains(t, err.Error(), w.file, "and names the file")
			})
		}
	}
}

// TestRemoveSandboxBlocks_ChangesNothingOutsideTheWorktree: taking the block out
// follows the same rule as putting it in.
func TestRemoveSandboxBlocks_ChangesNothingOutsideTheWorktree(t *testing.T) {
	for _, file := range []string{ClaudeMdFile, AgentsMdFile} {
		t.Run(file, func(t *testing.T) {
			wt, outside := t.TempDir(), filepath.Join(t.TempDir(), "file")
			makeFile(t, outside, "mine\n\n"+testBlock+"\n")
			makeLink(t, outside, filepath.Join(wt, file))

			err := RemoveSandboxBlocks(wt)

			assert.Equal(t, "mine\n\n"+testBlock+"\n", content(t, filepath.Dir(outside))[outside])
			require.Error(t, err)
			assert.Contains(t, err.Error(), file)
		})
	}
}

// TestWriters_KeepLinksThatStayInside: many projects link CLAUDE.md to AGENTS.md,
// or keep an agent's folder elsewhere in the project. The link stays and the
// file it leads to is written.
func TestWriters_KeepLinksThatStayInside(t *testing.T) {
	links := []struct {
		name string
		make func(t *testing.T, worktree, file string) (link, target string)
	}{
		{"file_link", func(t *testing.T, wt, file string) (string, string) {
			link, target := filepath.Join(wt, file), filepath.Join(wt, "shared", "file")
			makeFile(t, target, before)
			rel, err := filepath.Rel(filepath.Dir(link), target)
			require.NoError(t, err)
			makeLink(t, rel, link)
			return link, target
		}},
		{"absolute_file_link", func(t *testing.T, wt, file string) (string, string) {
			link, target := filepath.Join(wt, file), filepath.Join(wt, "shared", "file")
			makeFile(t, target, before)
			makeLink(t, target, link)
			return link, target
		}},
		{"file_link_to_a_missing_file", func(t *testing.T, wt, file string) (string, string) {
			link := filepath.Join(wt, file)
			makeLink(t, "new-file", link)
			return link, filepath.Join(filepath.Dir(link), "new-file")
		}},
		{"folder_link", func(t *testing.T, wt, file string) (string, string) {
			if filepath.Dir(file) == "." {
				t.Skip("this file is not in a folder")
			}
			link, folder := filepath.Join(wt, filepath.Dir(file)), filepath.Join(wt, "shared")
			target := filepath.Join(folder, filepath.Base(file))
			makeFile(t, target, before)
			rel, err := filepath.Rel(filepath.Dir(link), folder)
			require.NoError(t, err)
			makeLink(t, rel, link)
			return link, target
		}},
	}
	for _, w := range fileWriters {
		for _, l := range links {
			t.Run(w.name+"/"+l.name, func(t *testing.T) {
				wt := t.TempDir()
				link, target := l.make(t, wt, filepath.FromSlash(w.file))

				require.NoError(t, w.write(wt))

				info, err := os.Lstat(link)
				require.NoError(t, err)
				assert.NotZero(t, info.Mode()&os.ModeSymlink, "the link is kept")
				data, err := os.ReadFile(target) //nolint:gosec // a t.TempDir path this test wrote
				require.NoError(t, err)
				assert.Contains(t, string(data), "mgit", "the file it leads to is written")
			})
		}
	}
}

// TestInstallCooperativeAdapters_OneRefusalLeavesTheOthers: a file that cannot be
// written for one agent does not cost the others their routing.
func TestInstallCooperativeAdapters_OneRefusalLeavesTheOthers(t *testing.T) {
	wt, outside := t.TempDir(), t.TempDir()
	makeLink(t, outside, filepath.Join(wt, ".codex"))

	err := InstallCooperativeAdapters(wt, "mgit", SandboxEnv{})

	assert.Empty(t, content(t, outside))
	require.Error(t, err)
	assert.Contains(t, err.Error(), CodexHooksFile)
	assert.FileExists(t, filepath.Join(wt, ".cursor", "hooks.json"))
	assert.FileExists(t, filepath.Join(wt, EnvrcFile))
}
