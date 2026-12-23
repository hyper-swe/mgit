package git

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
	"github.com/hyper-swe/mgit/internal/store/gitref"
	"github.com/hyper-swe/mgit/internal/store/gittree"
	"github.com/hyper-swe/mgit/internal/treefs"
)

// This file is the bridge between mgit's bare .mgit/ object store and the
// project's working files on disk. Because the store has NO go-git worktree,
// mgit reads and writes project files itself, rooted at Repository.Root(), and
// always EXCLUDES .mgit/ (mgit's own store) and .git/ (the project's git repo,
// which is sacrosanct and must never be read or written by mgit).
// Refs: MGIT-14.3, MGIT-14.4, ADR-001 (amendment 2026-06-22)

// excludedName reports a directory name mgit must never traverse or touch, AT ANY
// DEPTH: its own store, and a git repository.
//
// Depth matters, and checking only the top level was a real defect. A `.git`
// at the root was excluded correctly while `testdata/inner/.git/HEAD` — a
// vendored checkout, a sub-project, a git fixture under test data — had a top
// component of `testdata` and so was walked, hashed and absorbed into the
// base. The damage then surfaced somewhere else entirely: every later
// `mgit work` on that repo died inside go-git's tree walker, which refuses
// `.git` as a path component. Refs: MGIT-157, MGIT-14.3, MGIT-14.4
//
// A name that some disk takes for one of the two counts as well.
func excludedName(name string) bool { return gittree.Reserved(name) }

// isExcludedPath reports whether any component of a slash-separated relative
// path is an excluded directory name. A `.git` is a repository boundary
// wherever it sits — content under one belongs to that repository, not to this
// project — so the test is per-component, not per-prefix. Refs: MGIT-157
func isExcludedPath(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if excludedName(part) {
			return true
		}
	}
	return false
}

// headFiles returns a flat map of every file path → blobEntry (hash + mode)
// tracked at HEAD, recursing into subtrees. This is the baseline for status
// and commit-building; the mode is carried so commits and checkouts preserve
// git's regular/executable/symlink distinction. Refs: MGIT-14.7
func (r *Repository) headFiles() (map[string]blobEntry, error) {
	headRef, err := r.currentRef()
	if err != nil {
		return nil, fmt.Errorf("resolve HEAD: %w", err)
	}
	commit, err := r.repo.CommitObject(headRef.Hash())
	if err != nil {
		return nil, fmt.Errorf("get HEAD commit: %w", err)
	}
	tree, err := commit.Tree()
	if err != nil {
		return nil, fmt.Errorf("get HEAD tree: %w", err)
	}
	return flattenTree(r.repo.Storer, tree)
}

// workingFileContent reads a single project file by its project-relative path
// and returns the bytes that should be stored as its git blob together with the
// git file mode to record for it. It uses os.Lstat (NOT os.Stat) so a symlink
// is detected rather than dereferenced: for a symlink the returned content is
// the LINK TEXT (the target path string) and the mode is 120000 — git-faithful,
// and it prevents committing an out-of-tree target's content as a regular blob
// (the exfiltration defect). Regular files return their content with mode
// 100644, or 100755 when the owner-executable bit is set. Refs: MGIT-14.7 (#2, #3)
func (r *Repository) workingFileContent(rel string) ([]byte, filemode.FileMode, error) {
	if err := validateRelPath(rel); err != nil {
		return nil, filemode.Empty, err
	}
	abs := filepath.Join(r.root, filepath.FromSlash(rel))
	info, err := os.Lstat(abs)
	if err != nil {
		return nil, filemode.Empty, fmt.Errorf("stat working file %s: %w", rel, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, rerr := os.Readlink(abs)
		if rerr != nil {
			return nil, filemode.Empty, fmt.Errorf("read symlink %s: %w", rel, rerr)
		}
		return []byte(target), filemode.Symlink, nil
	}
	if hasNoContent(info.Mode()) {
		return nil, filemode.Empty, fmt.Errorf("read working file %s: it is a pipe, socket or device", rel)
	}
	data, err := os.ReadFile(abs) //nolint:gosec // path validated against root and excluded dirs
	if err != nil {
		return nil, filemode.Empty, fmt.Errorf("read working file %s: %w", rel, err)
	}
	mode := filemode.Regular
	if info.Mode().Perm()&0o100 != 0 {
		mode = filemode.Executable
	}
	return data, mode, nil
}

// hasNoContent reports an entry that git does not track and that must not be
// opened: reading a pipe could wait for ever.
func hasNoContent(mode fs.FileMode) bool {
	return mode&(fs.ModeNamedPipe|fs.ModeSocket|fs.ModeDevice) != 0
}

// listWorkingFiles walks the project root and returns the sorted set of
// project-relative file paths, excluding .mgit/ and .git/. Directories are not
// included. Symlinks are NOT followed by filepath.WalkDir, so a symlink entry
// is reported as a non-directory file path and tracked as a symlink (its link
// text), never traversed into. Ignore rules hide untracked paths only
// (ignoreFilter). Refs: MGIT-14.7 (#2), MGIT-32, MGIT-269
func (r *Repository) listWorkingFiles() ([]string, error) {
	matcher, err := r.ignoreMatcher()
	if err != nil {
		return nil, err
	}
	ignored := &ignoreFilter{repo: r, matcher: matcher}
	var paths []string
	err = filepath.WalkDir(r.root, func(abs string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(r.root, abs)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		// Excluded AT ANY DEPTH, not just at the root: a nested .git is another
		// repository's boundary, and everything under it is that repository's,
		// never this project's content. Refs: MGIT-157
		if excludedName(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		// Another mgit root nested in the tree — a linked worktree, or a separate
		// store — is not this project's content, WHEREVER it sits. Without this,
		// a worktree materialized inside the repo root is walked and hashed by
		// every later fingerprint (quadratic as a worker pool warms up) and,
		// worse, ABSORBED into the shared base by the auto-resync, so each new
		// worktree materializes a copy of every earlier one.
		// Refs: MGIT-120, ADR-008 §2
		if d.IsDir() && isNestedMgitRoot(abs) {
			return filepath.SkipDir
		}
		// Honor .gitignore (MGIT-32) for UNTRACKED paths, as git does: an
		// ignored directory with nothing tracked under it is not descended, and
		// an ignored untracked file is not listed, so `mgit status`/`add .` see
		// only trackable working files. A path git or mgit tracks is listed
		// whatever the rules say (MGIT-269). .git/.mgit are excluded above
		// UNCONDITIONALLY (sacrosanct, never subject to ignore rules).
		hide, err := ignored.hides(rel, d.IsDir())
		if err != nil {
			return err
		}
		if hide {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || hasNoContent(d.Type()) {
			return nil
		}
		paths = append(paths, rel)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk working tree: %w", err)
	}
	return paths, nil
}

// isNestedMgitRoot reports whether dir holds its own `.mgit` — i.e. it is a
// linked worktree or a separate mgit store nested inside this project's tree.
//
// It tests for the DIRECTORY, not the worktree marker inside it, on purpose: a
// concurrent `mgit work` creates its worktree's `.mgit` and only then fills in
// content and the marker, so a marker-only test would leave a window in which
// a peer's half-materialized worktree is walked and absorbed. It is also
// self-describing — no registry lookup — so it covers worktrees whose
// registration was pruned and stores this repo has never heard of.
// Refs: MGIT-120, FR-16, ADR-007
func isNestedMgitRoot(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, mgitDirName))
	return err == nil
}

// ignoreMatcher builds a gitignore matcher from the project's .gitignore files
// (root + nested, with negation), via go-git's matcher so the semantics match
// git exactly. It is rebuilt per status/add walk so newly written rules take
// effect immediately. .git/.mgit are excluded by the walk regardless, so their
// internal .gitignore files (if any) never affect project matching.
// Shared info/exclude rules also apply to Git linked worktrees.
// Refs: MGIT-32, MGIT-295
func (r *Repository) ignoreMatcher() (gitignore.Matcher, error) {
	fs := newIgnoreReadFS(r.root)
	exclude, err := gitref.CommonExcludePath(r.root)
	if err != nil && !errors.Is(err, gitref.ErrNoGit) {
		return nil, fmt.Errorf("resolve Git exclusions: %w; restore the Git directory and run git worktree repair, or recreate the worktree before retrying", err)
	}
	fs.commonExclude = exclude
	patterns, err := gitignore.ReadPatterns(fs, nil)
	if err != nil {
		return nil, fmt.Errorf("read gitignore patterns: %w", err)
	}
	return gitignore.NewMatcher(patterns), nil
}

// blobHashOfWorkingFile returns the git blob hash a working file's content
// would have, WITHOUT storing it. Used by Status to detect changes. It hashes
// the SAME bytes that would be committed (link text for a symlink, raw content
// otherwise) so a symlink does not perpetually appear modified. Refs: MGIT-14.7
func (r *Repository) blobHashOfWorkingFile(rel string) (plumbing.Hash, error) {
	data, _, err := r.workingFileContent(rel)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	obj := &plumbing.MemoryObject{}
	obj.SetType(plumbing.BlobObject)
	if _, err := obj.Write(data); err != nil {
		return plumbing.ZeroHash, fmt.Errorf("hash working file %s: %w", rel, err)
	}
	return obj.Hash(), nil
}

// materializeTree makes the entries of target present under root and removes the
// paths in remove. It looks at every path before it changes anything: when a
// folder of a path is not a real folder, a folder with other content is where a
// file belongs, or a file that is not in tracked is there under another spelling
// of the path, it changes nothing. tracked holds the paths the caller's old
// version has; those in remove are among them.
//
// The order is fixed. Removals come first, so a tracked link can become a folder
// and a tracked folder a link. Links come last, so no entry of target can be
// written below a link of target. Refs: MGIT-14.7, NFR-5.6
func (r *Repository) materializeTree(root string, target map[string]blobEntry, remove []string, tracked map[string]bool) error {
	tree, err := treefs.Open(root)
	if err != nil {
		return fmt.Errorf("open working tree: %w", err)
	}
	defer func() { _ = tree.Close() }()
	paths := make([]string, 0, len(target))
	for path := range target {
		paths = append(paths, path)
	}
	isLink := func(path string) bool { return target[path].mode == filemode.Symlink }
	sort.Slice(paths, func(i, j int) bool {
		if isLink(paths[i]) != isLink(paths[j]) {
			return isLink(paths[j])
		}
		return paths[i] < paths[j]
	})
	removed := make(map[string]bool, len(remove))
	for _, path := range remove {
		removed[path] = true
	}
	known := make(map[string]bool, len(tracked))
	for path := range tracked {
		known[gittree.Fold(path)] = true
	}
	for _, path := range append(append([]string(nil), paths...), remove...) {
		if err := checkEntry(tree, path, removed); err != nil {
			return err
		}
		if known[gittree.Fold(path)] {
			continue
		}
		name, folder, err := tree.Spelling(path)
		if err != nil {
			return fmt.Errorf("working file %s: %w", path, err)
		}
		if name != "" && !folder {
			return fmt.Errorf("working file %s: this disk takes it for the untracked file %s; move that file first", path, name)
		}
	}
	for _, path := range remove {
		if err := tree.Remove(path); err != nil {
			return fmt.Errorf("remove %s: %w", path, err)
		}
	}
	for _, path := range paths {
		if err := r.writeEntry(tree, path, target[path]); err != nil {
			return err
		}
	}
	return nil
}

// checkEntry refuses a path that materializeTree could not write or remove.
func checkEntry(tree *treefs.Tree, path string, removed map[string]bool) error {
	info, err := tree.Lstat(path)
	var parent *treefs.ParentError
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case errors.As(err, &parent):
		if removed[parent.Folder] {
			return nil // removed before anything is written
		}
		return fmt.Errorf("mkdir for %s: %w", path, err)
	case err != nil:
		return fmt.Errorf("working file %s: %w", path, err)
	case !info.IsDir():
		return nil
	}
	only, err := tree.HoldsOnly(path, func(p string) bool { return removed[p] })
	if err != nil {
		return fmt.Errorf("working file %s: %w", path, err)
	}
	if !only {
		return fmt.Errorf("working file %s: a folder with other files is in its place; move it first", path)
	}
	return nil
}

// writeEntryToDir materializes a single tree entry under root. See writeEntry.
func (r *Repository) writeEntryToDir(root, rel string, entry blobEntry) error {
	tree, err := treefs.Open(root)
	if err != nil {
		return fmt.Errorf("open working tree: %w", err)
	}
	defer func() { _ = tree.Close() }()
	return r.writeEntry(tree, rel, entry)
}

// writeEntry materializes a single tree entry (blob + git mode) onto the file at
// the given relative path in tree, creating parent directories as needed. A
// symlink entry (120000) is recreated as an actual symlink whose target is the
// blob's link text; a regular/executable entry is written as a file with the
// matching permission bits (so the executable bit survives a round-trip). Any
// pre-existing file at the path is replaced. rel is validated, and only real
// folders of tree are used on the way. Refs: MGIT-14.7 (#2, #3), MGIT-17
func (r *Repository) writeEntry(tree *treefs.Tree, rel string, entry blobEntry) error {
	if err := validateRelPath(rel); err != nil {
		return err
	}
	data, err := r.blobContent(entry.hash)
	if err != nil {
		return fmt.Errorf("materialize %s: %w", rel, err)
	}
	if entry.mode == filemode.Symlink {
		if err := tree.WriteLink(rel, string(data)); err != nil {
			return fmt.Errorf("write symlink %s: %w", rel, err)
		}
		return nil
	}
	perm := os.FileMode(0o600)
	if entry.mode == filemode.Executable {
		perm = 0o700
	}
	if err := tree.ReplaceFile(rel, bytes.NewReader(data), perm); err != nil {
		return fmt.Errorf("write working file %s: %w", rel, err)
	}
	return nil
}

// updateFile writes content to the file rel under root and keeps the mode of a
// file already there. A link at rel is replaced, never written through.
func updateFile(root, rel string, content []byte, perm os.FileMode) error {
	tree, err := treefs.Open(root)
	if err != nil {
		return err
	}
	defer func() { _ = tree.Close() }()
	return tree.UpdateFile(rel, bytes.NewReader(content), perm)
}

// blobContent loads and returns the raw content of the blob at blobHash from
// the .mgit object store. Callers add path context to any returned error.
func (r *Repository) blobContent(blobHash plumbing.Hash) ([]byte, error) {
	blob, err := r.repo.BlobObject(blobHash)
	if err != nil {
		return nil, fmt.Errorf("load blob %s: %w", blobHash, err)
	}
	reader, err := blob.Reader()
	if err != nil {
		return nil, fmt.Errorf("read blob %s: %w", blobHash, err)
	}
	defer reader.Close() //nolint:errcheck // best-effort close after copy
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("read blob %s: %w", blobHash, err)
	}
	return data, nil
}

// validateRelPath rejects empty, absolute, parent-escaping, or excluded paths.
func validateRelPath(rel string) error {
	if rel == "" {
		return fmt.Errorf("path must not be empty")
	}
	clean := filepath.ToSlash(filepath.Clean(rel))
	if filepath.IsAbs(rel) || strings.HasPrefix(clean, "../") || clean == ".." {
		return fmt.Errorf("path escapes project root: %s", rel)
	}
	if isExcludedPath(clean) {
		return fmt.Errorf("path is in an excluded directory: %s", rel)
	}
	return nil
}
