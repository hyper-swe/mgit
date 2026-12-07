package staging

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/storer"
	"github.com/go-git/go-git/v5/storage/filesystem"
	"github.com/hyper-swe/mgit/internal/store/gittree"
)

// BuildForGuest is Build, then, unless guestRepo is false, a repository of
// the guest's own: the staged files as one base commit, with none of the
// host's history. The repository is made with go-git, in process: no git
// binary runs, so no host git configuration, hook, template or environment
// variable (GIT_DIR, GIT_INDEX_FILE, GIT_OBJECT_DIRECTORY) can reach it, and
// it cannot write to any repository but the staged tree's own. The base
// commit has a fixed identity and a fixed date, so it is the same commit
// for the same files. The private .mgit store is excluded from it.
// An error is returned, never dropped; --no-guest-repo is the way to launch
// without the repository. Refs: FEAT-6.114.1, SEC-03
func BuildForGuest(worktreePath, privateStorePath, stagingDir string, guestRepo bool) error {
	if err := Build(worktreePath, privateStorePath, stagingDir); err != nil {
		return err
	}
	if !guestRepo {
		return nil
	}
	tracked, err := taskBasePaths(privateStorePath)
	if err != nil {
		return fmt.Errorf("guest repository (launch with --no-guest-repo to skip it): %w", err)
	}
	if err := initGuestRepo(stagingDir, tracked); err != nil {
		return fmt.Errorf("guest repository (launch with --no-guest-repo to skip it): %w", err)
	}
	return nil
}

// guestBaseCommitTime is the base commit's date: fixed, so the commit does
// not change from one launch to the next.
var guestBaseCommitTime = time.Unix(0, 0).UTC()

// omittedRoots keeps the entire subtree out when its top-level entry is
// skipped. A matching basename further down is not a top-level entry.
type omittedRoots map[string]bool

func (r omittedRoots) Match(path []string, _ bool) gitignore.MatchResult {
	if len(path) > 0 && r[path[0]] {
		return gitignore.Exclude
	}
	return gitignore.NoMatch
}

// trackedPaths keeps every file mgit tracks in the base commit, whatever the
// ignore rules say: the user added it to Git by force. It holds each tracked
// path and each directory above one, so an ignored directory with a tracked
// file in it is still walked. The value says which paths are directories: a
// file found where a directory is tracked is not tracked. The rules still
// apply to every other path.
type trackedPaths map[string]bool

func (t trackedPaths) holds(name string, isDir bool) bool {
	dir, ok := t[name]
	return ok && dir == isDir
}

func (t trackedPaths) Match(path []string, isDir bool) gitignore.MatchResult {
	if t.holds(strings.Join(path, "/"), isDir) {
		return gitignore.Include
	}
	return gitignore.NoMatch
}

func (t trackedPaths) add(file string) {
	t[file] = false
	for p := path.Dir(file); p != "."; p = path.Dir(p) {
		t[p] = true
	}
}

// taskBasePaths reads what mgit tracks from the commit at the private store's
// HEAD, the task's base. A task worktree has no .git, and this commit holds
// what Git had committed, force-added files included. A store whose HEAD
// names no commit tracks nothing; a base that cannot be read is an error.
// Refs: FEAT-6.114.5
func taskBasePaths(privateStorePath string) (trackedPaths, error) {
	store := filesystem.NewStorage(osfs.New(privateStorePath), cache.NewObjectLRUDefault())
	tracked := trackedPaths{}
	head, err := storer.ResolveReference(store, plumbing.HEAD)
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return tracked, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the task base: %w", err)
	}
	commit, err := object.GetCommit(store, head.Hash())
	if err != nil {
		return nil, fmt.Errorf("read the task base commit %s: %w", head.Hash(), err)
	}
	tree, err := commit.Tree()
	if err != nil {
		return nil, fmt.Errorf("read the task base tree: %w", err)
	}
	// listing a tree's files stops silently at a directory that cannot be read
	if err := gittree.Check(store, tree); err != nil {
		return nil, fmt.Errorf("read the task base tree: %w", err)
	}
	if err := tree.Files().ForEach(func(f *object.File) error {
		tracked.add(f.Name)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list the task base files: %w", err)
	}
	return tracked, nil
}

func initGuestRepo(dir string, tracked trackedPaths) error {
	repo, err := git.PlainInitWithOptions(dir, &git.PlainInitOptions{
		InitOptions: git.InitOptions{DefaultBranch: plumbing.NewBranchReferenceName("main")},
	})
	if err != nil {
		return fmt.Errorf("init: %w", err)
	}
	// the private store is the guest's mgit store, not part of its files
	exclude := filepath.Join(dir, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(exclude), 0o750); err != nil {
		return err
	}
	if err := os.WriteFile(exclude, []byte(GuestStoreName+"/\n"), 0o600); err != nil {
		return err
	}
	wt, err := repo.Worktree()
	if err != nil {
		return err
	}
	// Decide which top-level entries to omit before the single bulk add.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	// A path named to Add is added even when the project's ignore rules hide
	// it (go-git applies them only while it walks a directory), so a
	// top-level file such as debug.log is checked here against the same rules.
	// The file stays delivered; it is only not in the base commit.
	patterns, err := gitignore.ReadPatterns(wt.Filesystem, nil)
	if err != nil {
		return fmt.Errorf("read ignore rules: %w", err)
	}
	ignored := gitignore.NewMatcher(patterns)
	omit := omittedRoots{".git": true, GuestStoreName: true}
	for _, e := range entries {
		if !tracked.holds(e.Name(), e.IsDir()) && ignored.Match([]string{e.Name()}, e.IsDir()) {
			omit[e.Name()] = true
		}
	}
	// A separate Add for each entry computes whole-tree status and writes
	// the index repeatedly. All computes status once and still applies
	// the project's nested ignore rules as well as the exclusions above.
	// Of two matching patterns the later one wins: tracked files override the
	// project's rules, and the omitted entries override both.
	wt.Excludes = append(wt.Excludes, tracked, omit)
	if err := wt.AddWithOptions(&git.AddOptions{All: true}); err != nil {
		return fmt.Errorf("add staged files: %w", err)
	}
	sig := &object.Signature{Name: "mgit", Email: "mgit@localhost", When: guestBaseCommitTime}
	if _, err := wt.Commit("base: the files this sandbox was given", &git.CommitOptions{
		Author: sig, Committer: sig, AllowEmptyCommits: true,
	}); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}
