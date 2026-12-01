package staging

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// FEAT-6.114.1: by default the guest is given a repository of its own: the
// staged files as ONE base commit, none of the host's history. It is made
// in process (go-git), so nothing in the host's git environment reaches it,
// and nothing of the host's history is in the delivered tree.

func commitAll(t *testing.T, dir, subject string) {
	t.Helper()
	repo, err := git.PlainOpen(dir)
	require.NoError(t, err)
	wt, err := repo.Worktree()
	require.NoError(t, err)
	require.NoError(t, wt.AddWithOptions(&git.AddOptions{All: true}))
	sig := &object.Signature{Name: "host", Email: "host@example.test", When: time.Now()}
	_, err = wt.Commit(subject, &git.CommitOptions{Author: sig, Committer: sig, AllowEmptyCommits: true})
	require.NoError(t, err)
}

func commitCount(t *testing.T, dir string) int {
	t.Helper()
	repo, err := git.PlainOpen(dir)
	require.NoError(t, err)
	it, err := repo.Log(&git.LogOptions{All: true})
	if err != nil { // no commits yet
		return 0
	}
	n := 0
	require.NoError(t, it.ForEach(func(*object.Commit) error { n++; return nil }))
	return n
}

// hostRepoWithHistory is a worktree with three commits whose subjects are
// recognizable, so a leak is found by text.
func hostRepoWithHistory(t *testing.T) string {
	t.Helper()
	wt := t.TempDir()
	_, err := git.PlainInit(wt, false)
	require.NoError(t, err)
	for i, subject := range []string{"HOST-HISTORY-ONE", "HOST-HISTORY-TWO", "HOST-HISTORY-THREE"} {
		require.NoError(t, os.WriteFile(filepath.Join(wt, "f.txt"), []byte(strings.Repeat("x", i+1)+"\n"), 0o600))
		commitAll(t, wt, subject)
	}
	require.NoError(t, os.WriteFile(filepath.Join(wt, "g.txt"), []byte("untracked work\n"), 0o600))
	return wt
}

func TestTheGuestGetsAFreshRepoWithOneBaseCommit(t *testing.T) {
	wt := hostRepoWithHistory(t)
	stage := filepath.Join(t.TempDir(), "stage")
	require.NoError(t, BuildForGuest(wt, privateStoreWith(t), stage, true))

	assert.Equal(t, 1, commitCount(t, stage), "exactly one commit")
	repo, err := git.PlainOpen(stage)
	require.NoError(t, err)
	head, err := repo.Head()
	require.NoError(t, err)
	assert.Equal(t, "refs/heads/main", head.Name().String())
	c, err := repo.CommitObject(head.Hash())
	require.NoError(t, err)
	files, err := c.Files()
	require.NoError(t, err)
	var names []string
	require.NoError(t, files.ForEach(func(f *object.File) error { names = append(names, f.Name); return nil }))
	assert.Contains(t, names, "f.txt")
	assert.Contains(t, names, "g.txt", "the staged files, tracked or not on the host, are the base")
	for _, n := range names {
		assert.False(t, strings.HasPrefix(n, ".mgit"), "the private store is not part of the base: %s", n)
		assert.False(t, strings.HasPrefix(n, ".git/"), n)
	}
	// git (not go-git) reads info/exclude, which keeps the store out of status
	ex, err := os.ReadFile(filepath.Join(stage, ".git", "info", "exclude")) //nolint:gosec // G304: test-only; a path under this test's own temp dir
	require.NoError(t, err)
	assert.Contains(t, string(ex), ".mgit/")
}

// With a git binary at hand, the three commands an agent runs work on the
// delivered tree and see an edit.
func TestGitCommandsWorkOnTheDeliveredRepo(t *testing.T) {
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed: this test runs the real commands")
	}
	wt := hostRepoWithHistory(t)
	stage := filepath.Join(t.TempDir(), "stage")
	require.NoError(t, BuildForGuest(wt, privateStoreWith(t), stage, true))
	run := func(args ...string) string {
		out, rerr := exec.Command(gitBin, append([]string{"-C", stage}, args...)...).CombinedOutput() //nolint:gosec // G204: git found on PATH, test-only arguments
		require.NoError(t, rerr, "git %v: %s", args, out)
		return strings.TrimSpace(string(out))
	}
	assert.Regexp(t, `^[0-9a-f]{40}$`, run("rev-parse", "HEAD"))
	assert.Empty(t, run("status", "--porcelain"))
	run("diff", "--exit-code")
	require.NoError(t, os.WriteFile(filepath.Join(stage, "f.txt"), []byte("changed\n"), 0o600))
	assert.Contains(t, run("diff", "--stat"), "f.txt")
}

func TestTheGuestRepoCarriesNoHostHistory(t *testing.T) {
	wt := hostRepoWithHistory(t)
	stage := filepath.Join(t.TempDir(), "stage")
	require.NoError(t, BuildForGuest(wt, privateStoreWith(t), stage, true))

	var all strings.Builder
	require.NoError(t, filepath.WalkDir(filepath.Join(stage, ".git"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, _ := os.ReadFile(p) //nolint:gosec // G304: test-only; walking this test's own temp dir
		all.Write(raw)
		return nil
	}))
	for _, leak := range []string{"HOST-HISTORY", "host@example.test"} {
		assert.NotContains(t, all.String(), leak, "nothing of the host's history is in the delivered repo")
	}
}

func TestWithTheFlagOffTheGuestGetsNoRepo(t *testing.T) {
	wt := hostRepoWithHistory(t)
	stage := filepath.Join(t.TempDir(), "stage")
	require.NoError(t, BuildForGuest(wt, privateStoreWith(t), stage, false))
	_, err := os.Lstat(filepath.Join(stage, ".git"))
	assert.True(t, os.IsNotExist(err), "no .git when the repo is off")
}

func TestARepoIsMadeEvenWhenTheWorktreeHasNoGit(t *testing.T) {
	wt := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(wt, "a.txt"), []byte("a\n"), 0o600))
	stage := filepath.Join(t.TempDir(), "stage")
	require.NoError(t, BuildForGuest(wt, privateStoreWith(t), stage, true))
	assert.Equal(t, 1, commitCount(t, stage))
}

func TestTheBaseCommitIsTheSameForTheSameFiles(t *testing.T) {
	wt := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(wt, "a.txt"), []byte("a\n"), 0o600))
	hash := func() string {
		stage := filepath.Join(t.TempDir(), "stage")
		require.NoError(t, BuildForGuest(wt, privateStoreWith(t), stage, true))
		repo, err := git.PlainOpen(stage)
		require.NoError(t, err)
		h, err := repo.Head()
		require.NoError(t, err)
		return h.Hash().String()
	}
	assert.Equal(t, hash(), hash(), "a fixed identity and a fixed date")
}

// The host's git environment reaches nothing: a launch made from a git hook
// or a `git -C` wrapper has GIT_DIR, GIT_INDEX_FILE and GIT_OBJECT_DIRECTORY
// set, pointing at a host repository. The staged tree's own repository is
// made, and that repository is left exactly as it was.
func TestTheHostsGitEnvironmentReachesNoOtherRepository(t *testing.T) {
	for _, tc := range []struct {
		variable string
		value    func(other string) string
	}{
		{"GIT_DIR", func(o string) string { return filepath.Join(o, ".git") }},
		{"GIT_INDEX_FILE", func(o string) string { return filepath.Join(o, ".git", "index") }},
		{"GIT_OBJECT_DIRECTORY", func(o string) string { return filepath.Join(o, ".git", "objects") }},
	} {
		t.Run(tc.variable, func(t *testing.T) {
			other := hostRepoWithHistory(t)
			before := snapshotDir(t, filepath.Join(other, ".git"))
			t.Setenv(tc.variable, tc.value(other))

			wt := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(wt, "a.txt"), []byte("a\n"), 0o600))
			stage := filepath.Join(t.TempDir(), "stage")
			require.NoError(t, BuildForGuest(wt, privateStoreWith(t), stage, true))

			assert.Equal(t, before, snapshotDir(t, filepath.Join(other, ".git")), "the other repository is untouched")
			assert.Equal(t, 3, commitCount(t, other))
			assert.Equal(t, 1, commitCount(t, stage), "the staged tree has its own base commit")
		})
	}
}

// snapshotDir is every file under dir with its size and content hash input,
// so any write, however small, shows.
func snapshotDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, rerr := os.ReadFile(p) //nolint:gosec // G304: test-only; walking this test's own temp dir
		require.NoError(t, rerr)
		rel, _ := filepath.Rel(dir, p)
		out[rel] = string(raw)
		return nil
	}))
	return out
}

func TestAnErrorBuildingTheRepoReachesTheCaller(t *testing.T) {
	wt := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(wt, "a.txt"), []byte("a\n"), 0o600))
	// a file where the repository's directory would go
	stage := filepath.Join(t.TempDir(), "stage")
	require.NoError(t, os.MkdirAll(stage, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(stage, ".git"), []byte("not a directory"), 0o600))
	err := BuildForGuest(wt, privateStoreWith(t), stage, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--no-guest-repo", "the error names the way out")
}

// baseFiles lists the files in the guest repository's base commit.
func baseFiles(t *testing.T, dir string) []string {
	t.Helper()
	repo, err := git.PlainOpen(dir)
	require.NoError(t, err)
	head, err := repo.Head()
	require.NoError(t, err)
	c, err := repo.CommitObject(head.Hash())
	require.NoError(t, err)
	tree, err := c.Tree()
	require.NoError(t, err)
	var out []string
	require.NoError(t, tree.Files().ForEach(func(f *object.File) error { out = append(out, f.Name); return nil }))
	return out
}

// A file the project's own ignore rules hide is not part of the guest's base,
// at the top level or below it, as in a host repository. The file is still
// delivered: it is on disk, only not in the base commit. Refs: FEAT-6.114.1.1
func TestIgnoredFilesAreDeliveredButNotInTheBaseCommit(t *testing.T) {
	wt := t.TempDir()
	files := map[string]string{
		".gitignore":      "*.log\nbuild/\nonlydir/\n!keep.log\n",
		"keep.txt":        "k\n",
		"onlydir":         "regular file, not a directory\n",
		"keep.log":        "negated, so tracked\n",
		"debug.log":       "top-level ignored file\n",
		"build/out.bin":   "ignored directory\n",
		"sub/code.go":     "package sub\n",
		"sub/app.log":     "nested ignored file\n",
		"sub/.gitignore":  "local.txt\n",
		"sub/local.txt":   "ignored by the nested rules\n",
		"sub/tracked.txt": "t\n",
	}
	for rel, body := range files {
		p := filepath.Join(wt, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	}
	stage := filepath.Join(t.TempDir(), "stage")
	require.NoError(t, BuildForGuest(wt, privateStoreWith(t), stage, true))

	assert.ElementsMatch(t,
		[]string{".gitignore", "keep.txt", "onlydir", "keep.log", "sub/code.go", "sub/.gitignore", "sub/tracked.txt"},
		baseFiles(t, stage), "the base holds what a host repository would track")
	for _, rel := range []string{"debug.log", "build/out.bin", "sub/app.log", "sub/local.txt"} {
		_, err := os.Stat(filepath.Join(stage, rel))
		assert.NoError(t, err, "%s is still delivered to the guest", rel)
	}
}

// A file mgit tracks is in the guest's base even when an ignore rule matches
// it: the user added it to Git by force, and mgit's base commit, which the
// private store carries, holds it. A task worktree has no .git, so that
// commit is what says which files are tracked. An untracked file the same
// rules match stays out. Refs: FEAT-6.114.5
func TestTrackedFilesThatMatchAnIgnoreRuleAreInTheBaseCommit(t *testing.T) {
	tracked := []string{
		".gitignore", "keep.txt", "forced.log", "build/kept.bin",
		"build/deep/kept.bin", "sub/forced.log",
	}
	untracked := []string{"debug.log", "build/out.bin", "build/deep/out.bin", "sub/other.log"}
	files := map[string]string{}
	for _, rel := range append(append([]string{}, tracked...), untracked...) {
		files[rel] = rel + "\n"
	}
	files[".gitignore"] = "*.log\nbuild/\n"
	wt := t.TempDir()
	writeFiles(t, wt, files)

	stage := filepath.Join(t.TempDir(), "stage")
	require.NoError(t, BuildForGuest(wt, privateStoreTracking(t, files, tracked), stage, true))

	assert.ElementsMatch(t, tracked, baseFiles(t, stage), "the base holds what mgit tracks")
	for _, rel := range untracked {
		_, err := os.Stat(filepath.Join(stage, rel))
		assert.NoError(t, err, "%s is still delivered to the guest", rel)
	}
}

// A tracked path the worktree no longer holds is not brought back, and does
// not stop the launch. Refs: FEAT-6.114.5
func TestATrackedFileMissingFromTheWorktreeStaysOutOfTheBaseCommit(t *testing.T) {
	files := map[string]string{
		".gitignore": "*.log\nbuild/\n", "keep.txt": "k\n",
		"gone.log": "g\n", "build/gone.bin": "b\n",
	}
	wt := t.TempDir()
	writeFiles(t, wt, map[string]string{".gitignore": files[".gitignore"], "keep.txt": files["keep.txt"]})
	priv := privateStoreTracking(t, files, []string{".gitignore", "keep.txt", "gone.log", "build/gone.bin"})

	stage := filepath.Join(t.TempDir(), "stage")
	require.NoError(t, BuildForGuest(wt, priv, stage, true))

	assert.ElementsMatch(t, []string{".gitignore", "keep.txt"}, baseFiles(t, stage))
}

// A directory is walked because it holds a tracked file. A file the worktree
// now has under that directory's name is not itself tracked, so the ignore
// rules still apply to it. Refs: FEAT-6.114.5
func TestAnIgnoredFileNamedAsATrackedDirectoryStaysOutOfTheBaseCommit(t *testing.T) {
	files := map[string]string{
		".gitignore": "out\nsub/gen\n", "out/kept.bin": "k\n", "sub/gen/kept.bin": "k\n",
	}
	wt := t.TempDir()
	writeFiles(t, wt, map[string]string{
		".gitignore": files[".gitignore"], "out": "now a file\n", "sub/gen": "now a file\n",
	})
	priv := privateStoreTracking(t, files, []string{".gitignore", "out/kept.bin", "sub/gen/kept.bin"})

	stage := filepath.Join(t.TempDir(), "stage")
	require.NoError(t, BuildForGuest(wt, priv, stage, true))

	assert.ElementsMatch(t, []string{".gitignore"}, baseFiles(t, stage))
}

// A base commit that cannot be read stops the launch; it never yields a guest
// base that silently leaves tracked files out. Refs: FEAT-6.114.5
func TestAnUnreadableTaskBaseStopsTheGuestRepo(t *testing.T) {
	wt := t.TempDir()
	writeFiles(t, wt, map[string]string{"keep.txt": "k\n"})
	priv := privateStoreWith(t)
	require.NoError(t, os.MkdirAll(filepath.Join(priv, "refs", "heads", "task"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(priv, "refs", "heads", "task", "x"),
		[]byte(strings.Repeat("1", 40)+"\n"), 0o600))

	err := BuildForGuest(wt, priv, filepath.Join(t.TempDir(), "stage"), true)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "task base")
}

// A task base that is only partly readable stops the launch as well. Without
// either object the tracked files under it cannot all be named, and a base
// that left some of them out must not be made. Refs: FEAT-6.114.5
func TestATaskBaseWithAMissingObjectStopsTheGuestRepo(t *testing.T) {
	for name, tracked := range map[string]struct {
		path string
		want string
	}{
		"a directory's tree": {path: "build", want: "read the task base tree"},
		"a file's content":   {path: "build/kept.bin", want: "list the task base files"},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{".gitignore": "build/\n", "keep.txt": "k\n", "build/kept.bin": "b\n"}
			wt := t.TempDir()
			writeFiles(t, wt, files)
			priv := privateStoreTracking(t, files, []string{".gitignore", "keep.txt", "build/kept.bin"})
			removeObject(t, priv, baseEntry(t, priv, tracked.path))

			err := BuildForGuest(wt, priv, filepath.Join(t.TempDir(), "stage"), true)

			require.Error(t, err)
			assert.Contains(t, err.Error(), tracked.want)
		})
	}
}

// A task base whose HEAD cannot be resolved, for any reason other than "there
// is no such reference", stops the launch. Only a missing reference means "no
// base yet"; treating every error that way would build a guest base that
// silently leaves the tracked files under an ignored directory out.
// A reference that names itself is one such HEAD. Refs: FEAT-6.114.5
func TestATaskBaseWhoseHeadCannotBeResolvedStopsTheGuestRepo(t *testing.T) {
	files := map[string]string{".gitignore": "build/\n", "keep.txt": "k\n", "build/kept.bin": "b\n"}
	wt := t.TempDir()
	writeFiles(t, wt, files)
	priv := privateStoreTracking(t, files, []string{".gitignore", "keep.txt", "build/kept.bin"})
	require.NoError(t, os.WriteFile(filepath.Join(priv, "HEAD"), []byte("ref: refs/heads/loop\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(priv, "refs", "heads", "loop"), []byte("ref: refs/heads/loop\n"), 0o600))

	err := BuildForGuest(wt, priv, filepath.Join(t.TempDir(), "stage"), true)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "read the task base")
}

// baseEntry is the object the private store's base commit holds at path.
func baseEntry(t *testing.T, store, path string) plumbing.Hash {
	t.Helper()
	repo, err := git.PlainOpen(filepath.Dir(store))
	require.NoError(t, err)
	head, err := repo.Head()
	require.NoError(t, err)
	commit, err := repo.CommitObject(head.Hash())
	require.NoError(t, err)
	tree, err := commit.Tree()
	require.NoError(t, err)
	entry, err := tree.FindEntry(path)
	require.NoError(t, err)
	return entry.Hash
}

func removeObject(t *testing.T, store string, hash plumbing.Hash) {
	t.Helper()
	require.NoError(t, os.Remove(filepath.Join(store, "objects", hash.String()[:2], hash.String()[2:])))
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(dir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	}
}

// privateStoreTracking is a private store whose HEAD commit holds the tracked
// paths, as a provisioned store holds the task's base commit.
func privateStoreTracking(t *testing.T, files map[string]string, tracked []string) string {
	t.Helper()
	dir := t.TempDir()
	writeFiles(t, dir, files)
	repo, err := git.PlainInit(dir, false)
	require.NoError(t, err)
	tree, err := repo.Worktree()
	require.NoError(t, err)
	for _, rel := range tracked {
		// a path named to Add is added even when an ignore rule matches it
		_, err := tree.Add(rel)
		require.NoError(t, err)
	}
	_, err = tree.Commit("task base", &git.CommitOptions{
		Author: &object.Signature{Name: "t", Email: "t@localhost", When: time.Unix(1, 0)},
	})
	require.NoError(t, err)
	store := filepath.Join(dir, ".git")
	require.ElementsMatch(t, tracked, baseFiles(t, dir), "the store tracks exactly these")
	return store
}
