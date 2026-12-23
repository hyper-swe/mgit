// Package staging builds the SEC-03 quarantined delivery tree every sandbox
// backend hands to its guest. It is the ONE security-critical implementation
// of the worktree-to-guest copy-and-land contract, shared by the firecracker
// (ext4 image), vzf (virtiofs share), and container (bind-mount) backends so
// the guarantee is defined in a single place rather than re-derived per
// backend.
//
// The guest is the hostile party. Build assembles a staging tree that contains
// ONLY the worktree's working-tree files plus a private, sandbox-local mgit
// object store laid in at <worktree>/.mgit, and it enforces the delivery
// invariants host-side, before the guest can act:
//
//   - any in-worktree store directory (.mgit/.git) at the worktree root is
//     dropped, so a packed clone's history never reaches the guest (finding
//     F-A) — the guest's only store is the private one laid in;
//   - any symlink whose resolved target ESCAPES the worktree is rejected
//     (ErrSymlinkEscape, finding F-A/NEW-2): a guest that could follow such a
//     link would reach host paths outside its quarantine.
//
// It fails closed: a single escaping symlink aborts the whole build, so a
// backend that propagates the error never delivers an unquarantined tree.
// Pure Go, host-only, OS-neutral.
// Refs: SEC-03, FR-17.3, FR-17.5, F-A/NEW-2
package staging

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/hyper-swe/mgit/internal/store/gittree"
)

// ErrSymlinkEscape is returned when a worktree symlink resolves to a target
// outside the worktree on delivery — a containment escape the host rejects
// before the guest can follow it (finding F-A/NEW-2). Backends errors.Is it
// to reject the launch as a quarantine failure. Refs: SEC-03, F-A/NEW-2
var ErrSymlinkEscape = errors.New("worktree symlink target escapes the worktree")

// GuestStoreName is the worktree-relative directory the private store is
// delivered at inside the guest — the .mgit the guest's mgit commits into and
// ServeLandHead serves. Mirrors quarantine.guestStoreName and the ADR-001
// amendment (MGIT-14): mgit's store is .mgit, never a .git at the worktree
// root. Refs: SEC-03, MGIT-14
const GuestStoreName = ".mgit"

// Build copies the worktree into stagingDir for delivery, enforcing the SEC-03
// invariants, then lays the private store in at <stagingDir>/.mgit. stagingDir
// is created (0700) if absent; it MUST be outside the worktree (it is
// sandbox-local host state, cleaned by teardown). The result is a tree a
// backend can pack/share/mount verbatim as the guest's worktree.
//
// It fails closed: a single escaping symlink aborts the whole build (the
// partial staging tree is the caller's to remove). Refs: SEC-03, F-A/NEW-2
func Build(worktreePath, privateStorePath, stagingDir string) error {
	if err := buildFiles(worktreePath, stagingDir); err != nil {
		return err
	}
	// Lay the private store in at <staging>/.mgit (the guest's only store).
	return copyTree(privateStorePath, filepath.Join(stagingDir, GuestStoreName))
}

// BuildFilesOnly is Build for a guest that gets no store at all: the same
// walk, the same refusals, and no .mgit laid in. A review guest reads a sealed
// lease of a few files and has nothing to commit into, so the delivered tree is
// the lease itself. Refs: SEC-03, FEAT-3.347.1.11
func BuildFilesOnly(worktreePath, stagingDir string) error {
	return buildFiles(worktreePath, stagingDir)
}

// BuildReadonlyLease stages only the two regular lease files in a fresh directory.
// Ownership comes from the daemon creating each file; the guest verifies it.
func BuildReadonlyLease(src, dst string) error {
	ents, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if len(ents) != 2 || ents[0].Name() != "attestation.json" || ents[1].Name() != "evidence.json" {
		return errors.New("unexpected lease contents")
	}
	if err := os.Mkdir(dst, 0700); err != nil {
		return err
	}
	for _, e := range ents {
		from := filepath.Join(src, e.Name())
		fi, err := os.Lstat(from)
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return errors.New("expected a regular lease file")
		}
		to := filepath.Join(dst, e.Name())
		if err := copyFile(from, to); err != nil {
			return err
		}
		if err := os.Chmod(to, 0440); err != nil { //nolint:gosec // G302: the reviewer reads via its primary group; neither owner nor group may write.
			return err
		}
	}
	return os.Chmod(dst, 0550) //nolint:gosec // group can read and traverse, not write
}

func buildFiles(worktreePath, stagingDir string) error {
	if err := os.MkdirAll(stagingDir, 0o700); err != nil {
		return fmt.Errorf("create staging dir: %w", err)
	}
	root := filepath.Clean(worktreePath)
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		// Drop any in-worktree git/mgit store DIRECTORY at any depth: the guest's
		// only store is the private one laid in below. A packed store would
		// defeat the rebind — at the root (a clone of the repo) OR nested (a
		// vendored/submodule clone like vendor/foo/.git), whose history would
		// otherwise reach the guest (finding F1, the deep form of F-A).
		if d.IsDir() && isStoreDir(rel) {
			return filepath.SkipDir
		}
		// A linked git worktree's .git is a FILE naming a path on the host.
		// Delivered, it hands the guest a host path it cannot follow and
		// makes git there fail with an error that names nothing fixable, so
		// it is dropped at any depth like a store directory (FEAT-6.114).
		if !d.IsDir() && isStoreDir(rel) {
			return nil
		}
		dst := filepath.Join(stagingDir, rel)
		return copyStagingEntry(root, path, rel, dst, d)
	})
	return err
}

// isStoreDir reports whether a worktree-relative path's base name is a git/mgit
// store directory (.mgit or .git) that must not be packed — at ANY depth, so a
// nested/vendored clone's store never reaches the guest, not just the root one.
// A name that some disk takes for one of the two counts as well.
func isStoreDir(rel string) bool {
	return gittree.Reserved(filepath.Base(rel))
}

// copyStagingEntry copies one walked worktree entry into the staging tree,
// rejecting any symlink whose resolved target escapes the worktree (SEC-03).
// A pipe, socket or device is left out.
func copyStagingEntry(root, path, rel, dst string, d os.DirEntry) error {
	switch {
	case d.IsDir():
		return os.MkdirAll(dst, 0o750)
	case d.Type()&os.ModeSymlink != 0:
		if err := AssertSymlinkWithin(root, path); err != nil {
			return err
		}
		target, err := os.Readlink(path)
		if err != nil {
			return fmt.Errorf("read symlink %s: %w", rel, err)
		}
		return os.Symlink(target, dst)
	case d.Type()&(os.ModeNamedPipe|os.ModeSocket|os.ModeDevice) != 0:
		// It has no content to deliver, and opening a pipe could wait for ever.
		return nil
	default:
		return copyFile(path, dst)
	}
}

// AssertSymlinkWithin rejects a symlink whose RESOLVED target escapes root.
// The target is resolved relative to the link's directory and fully evaluated
// so a chain of links cannot step outside. A link to a not-yet-existing
// in-root path is allowed; one pointing outside root (absolute or via ..) is
// rejected.
//
// BOTH SIDES ARE CANONICALISED THE SAME WAY (MGIT-166). The root is resolved
// through any symlinked prefix (macOS keeps /tmp and /var/folders behind
// links, so every `mgit work /tmp/...` worktree has one); the target must be
// too, or the comparison is between two namespaces. It used to be resolved
// only when it EXISTED, so a link to a not-yet-generated path under /tmp read
// as `../../..`-prefixed and was refused as an escape — a false positive with
// a containment message, on the documented agent path. Now the target's
// longest existing ancestor is resolved and the missing tail is re-appended,
// which also closes the mirror gap: a dangling leaf under an in-root directory
// link that points OUTSIDE resolves to where that link leads, and is refused.
//
// It is EXPORTED because both directions of the boundary need exactly this
// check and the guarantee must keep ONE implementation: delivery inbound
// passes the worktree root, and internal/sandboxd/artifactexport passes the
// exported subtree root outbound. Refs: SEC-03, F-A/NEW-2, MGIT-73, MGIT-166
func AssertSymlinkWithin(root, linkPath string) error {
	target, err := os.Readlink(linkPath)
	if err != nil {
		return fmt.Errorf("read symlink %s: %w", linkPath, err)
	}
	resolved := target
	if !filepath.IsAbs(resolved) {
		resolved = filepath.Join(filepath.Dir(linkPath), target)
	}
	resolved = canonicalize(filepath.Clean(resolved))
	cleanRoot := canonicalize(filepath.Clean(root))
	if resolved == cleanRoot {
		return nil
	}
	rel, err := filepath.Rel(cleanRoot, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("%w: symlink %s -> %s escapes the worktree", ErrSymlinkEscape, linkPath, target)
	}
	return nil
}

// canonicalize resolves every symlink on the EXISTING part of path and keeps
// the rest lexical: the longest ancestor EvalSymlinks accepts is resolved and
// the not-yet-existing tail is re-appended to it. A path with no existing
// ancestor at all is returned as given. This is what lets a dangling target
// be judged in the same namespace as its root. Refs: MGIT-166
func canonicalize(path string) string {
	tail := ""
	for cur := path; ; {
		if eval, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(eval, tail)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return path
		}
		tail = filepath.Join(filepath.Base(cur), tail)
		cur = parent
	}
}

// copyTree recursively copies src into dst (files, dirs, symlinks verbatim).
// Used to lay the private store into the staging tree; the private store is
// host-trusted (the host built it), so its symlinks (if any) are copied as-is.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		out := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(out, 0o750)
		case d.Type()&os.ModeSymlink != 0:
			target, lerr := os.Readlink(path)
			if lerr != nil {
				return fmt.Errorf("read symlink %s: %w", rel, lerr)
			}
			//nolint:gosec // G122: src is the HOST-BUILT private store (provision.Provisioner), not guest-controlled input; no TOCTOU surface from a hostile party. Worktree symlinks (the hostile source) go through copyStagingEntry, which rejects escapes first.
			return os.Symlink(target, out)
		default:
			return copyFile(path, out)
		}
	})
}

// copyFile copies a regular file from src to dst, preserving its mode.
//
// The mode is applied with an explicit chmod after the create, not left to
// O_CREATE. The kernel masks an O_CREATE mode with the CALLING process's
// umask, so a daemon running umask 0077 would deliver a host 0755 file into
// the guest at 0700 — a build script the agent then cannot execute, with
// nothing anywhere reporting that the mode changed. The symmetric defect in
// the outbound direction is MGIT-81. Refs: MGIT-81, FR-17.3, SEC-03
func copyFile(src, dst string) error {
	fi, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("stat %s: %w", src, err)
	}
	in, err := os.Open(src) //nolint:gosec // path from a manager-owned worktree/staging walk
	if err != nil {
		return fmt.Errorf("open %s: %w", src, err)
	}
	defer func() { _ = in.Close() }()
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return fmt.Errorf("mkdir for %s: %w", dst, err)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fi.Mode().Perm()) //nolint:gosec // manager-owned staging dir
	if err != nil {
		return fmt.Errorf("create %s: %w", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return fmt.Errorf("copy %s: %w", dst, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close %s: %w", dst, err)
	}
	if err := os.Chmod(dst, fi.Mode().Perm()); err != nil {
		return fmt.Errorf("chmod %s: %w", dst, err)
	}
	return nil
}

// GitMetadataNote says what the guest will and will not see of a worktree's
// git state, or "" when the worktree has none at its root. The guest is
// given the files and a private store, never the host repository's history
// (SEC-03), so git commands there find no repository; the note says so and
// names the one command that gives the guest a repository of its own. It
// never repeats what a .git pointer file says, since that is a host path.
// Refs: FEAT-6.114
func GitMetadataNote(worktreePath, taskID string) string {
	if _, err := os.Lstat(filepath.Join(worktreePath, ".git")); err != nil {
		return ""
	}
	return "note: this worktree has git metadata (a .git file or directory) and --no-guest-repo is set. The sandbox does not carry it: " +
		"the guest gets the files and a private mgit store, never the repository's history, so git commands in the guest find no repository.\n" +
		"  If a command there needs one, create it in the guest, from the worktree directory:\n" +
		"    mgit sandbox exec --task-id " + taskID + " -- sh -c 'git init -q && git add -A && git commit -qm base'\n" +
		"  (the guest image must include git).\n"
}
