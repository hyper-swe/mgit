package worktreesync

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/treefs"
)

// ErrConflict is returned when a blocked plan is handed to Apply. The
// all-or-nothing guarantee is enforced here rather than left to the caller's
// discipline.
//
// It IS model.ErrWorktreeSyncConflict, not a copy: the refusal crosses the
// manager, the service, the control plane and the CLI, and every one of those
// layers must be able to classify it as a conflict rather than parse its text.
// Refs: MGIT-71, MGIT-76
var ErrConflict = model.ErrWorktreeSyncConflict

// ErrUnsafePath is returned when a plan names a path that would resolve
// outside the tree being written. Refs: SEC-03
var ErrUnsafePath = errors.New("worktree sync path escapes the tree")

// BuildManifest hashes every regular file in a tree, keyed by its path
// relative to root.
//
// The private store is skipped: it is the guest's own, and sync never touches
// it (see skipPath). A missing tree yields an empty manifest rather than an
// error — a sandbox that has not been synced yet is an ordinary case.
// Symlinks are recorded by their target rather than followed, so a link and
// the file it points at are distinguishable and no link is traversed here.
// Every entry is reached through real folders of the tree only.
//
// An entry of any other kind, such as a pipe, is recorded by its kind and never
// opened: that could wait for ever, and the entry has no content to compare.
// Refs: MGIT-71, SEC-03
func BuildManifest(root string) (Manifest, error) {
	out := Manifest{}
	tree, err := treefs.Open(root)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("worktree sync: read tree %s: %w", root, err)
	}
	defer func() { _ = tree.Close() }()
	err = tree.Walk(func(e treefs.Entry) error {
		if e.Info.IsDir() {
			if skipPath(e.Path) {
				return fs.SkipDir
			}
			return nil
		}
		if skipPath(e.Path) {
			return nil
		}
		entry, err := settledEntry(e)
		if errors.Is(err, fs.ErrNotExist) {
			return nil // removed since it was listed
		}
		if err != nil {
			return fmt.Errorf("%s: %w", e.Path, err)
		}
		out[e.Path] = entry
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("worktree sync: read tree %s: %w", root, err)
	}
	return out, nil
}

// settledEntry is entryFor for a tree that is in use: a program that saves by
// renaming a new file over the old one replaces the entry between the look and
// the open, so it is looked at again a few times.
func settledEntry(e treefs.Entry) (Entry, error) {
	const looks = 4
	for look := 1; ; look++ {
		entry, err := entryFor(e)
		if !errors.Is(err, treefs.ErrChanged) || look == looks {
			return entry, err
		}
		next, againErr := e.Again()
		if againErr != nil {
			return Entry{}, againErr
		}
		if next.Info.IsDir() {
			return Entry{}, err // no file any more; the next listing walks it
		}
		e = next
	}
}

// entryFor hashes one entry. A symlink is hashed by its TARGET TEXT, never by
// following it: following would both leave the tree and conflate a link with
// its contents.
func entryFor(e treefs.Entry) (Entry, error) {
	mode := e.Info.Mode()
	if mode&os.ModeSymlink != 0 {
		target, err := e.Readlink()
		if err != nil {
			return Entry{}, err
		}
		sum := sha256.Sum256([]byte("symlink:" + target))
		return Entry{Hash: hex.EncodeToString(sum[:]), Mode: mode}, nil
	}
	if !mode.IsRegular() {
		return Entry{Mode: mode}, nil
	}
	f, err := e.Open()
	if err != nil {
		return Entry{}, err
	}
	defer func() { _ = f.Close() }()
	// Streamed, so a large file costs bounded memory.
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return Entry{}, err
	}
	return Entry{Hash: hex.EncodeToString(h.Sum(nil)), Mode: mode.Perm()}, nil
}

// Apply realizes a plan: it removes the named deletions from the guest's tree
// and copies the named paths into it from the host's freshly staged tree.
//
// It refuses a BLOCKED plan outright, so the all-or-nothing guarantee cannot
// be lost by a caller that forgets to check. It touches only what the plan
// names — never the whole tree — which is what leaves guest-created paths
// (node_modules, build caches) intact.
//
// Deletions come first: a link the host turned into a folder must be gone
// before the folder's files are written, and a renamed file whose new name
// differs only in letter case must not remove what was just written.
//
// Every path is reached through real folders of the guest's tree only. A
// folder that is something else by now is refused with ErrUnsafePath, also
// after the checks Sync made. Refs: MGIT-71, SEC-03
func Apply(stagedTree, guestTree string, plan Plan) error {
	if plan.Blocked() {
		return fmt.Errorf("%w: %d path(s)", ErrConflict, len(plan.Conflicts))
	}
	if len(plan.Update) > 0 {
		if err := os.MkdirAll(guestTree, 0o750); err != nil {
			return fmt.Errorf("worktree sync: open the guest tree: %w", err)
		}
	}
	guest, err := treefs.Open(guestTree)
	if os.IsNotExist(err) {
		return nil // nothing to remove from, and nothing to write
	}
	if err != nil {
		return fmt.Errorf("worktree sync: open the guest tree: %w", err)
	}
	defer func() { _ = guest.Close() }()
	for _, rel := range plan.Delete {
		if err := removeForGuest(guest, rel); err != nil {
			return fmt.Errorf("worktree sync: remove %s: %w", rel, asUnsafe(err))
		}
	}
	folders := folderNames{tree: guest}
	for _, rel := range plan.Update {
		if err := folders.removeRenamedFolders(rel); err != nil {
			return fmt.Errorf("worktree sync: rename a folder of %s: %w", rel, asUnsafe(err))
		}
		if err := copyInto(stagedTree, guest, rel, plan.create[rel]); err != nil {
			return fmt.Errorf("worktree sync: deliver %s: %w", rel, asUnsafe(err))
		}
	}
	return nil
}

// asUnsafe marks a path the tree refused, so callers classify it with
// ErrUnsafePath and need not know treefs.
func asUnsafe(err error) error {
	if errors.Is(err, treefs.ErrPath) || errors.Is(err, treefs.ErrParent) || errors.Is(err, treefs.ErrChanged) {
		return fmt.Errorf("%w: %w", ErrUnsafePath, err)
	}
	return err
}

// removeForGuest deletes a delivered path so that a RUNNING guest cannot read
// its old contents, even where the guest's view of the name outlives the
// unlink.
//
// WHY IT EMPTIES FIRST, measured on real KVM (MGIT-90). The share is a host
// directory the guest has mounted, and the guest's kernel caches name lookups
// for as long as the filesystem's entry timeout. On libkrun's Linux virtio-fs
// that timeout is ~5 SECONDS: after a plain unlink the guest's directory
// listing is correct immediately, but a process that had already looked the
// name up keeps resolving it — and reads THE OLD CONTENT — for those seconds.
// The verb meanwhile reported the delete as applied. That is the
// silent-staleness failure ADR-011 exists to prevent: an agent that removes a
// file and re-runs its tests would test the removed file and believe the
// result. (On macOS/libkrun the same measurement shows a 0.00s timeout, which
// is why this never surfaced there.)
//
// Emptying the file before unlinking closes the dangerous half. Truncation IS
// observed immediately — measured on both platforms — so a guest holding the
// stale name finds an EMPTY file rather than the old bytes: a build that reads
// it fails loudly instead of silently succeeding against deleted code. The
// name itself may linger briefly; that residual is documented rather than
// papered over.
//
// ONLY A REGULAR FILE IS EMPTIED (MGIT-168). A link has a stale NAME, never
// stale CONTENT, so the MGIT-90 argument does not apply to it and unlinking it
// directly loses nothing. A path that is already gone is not an error: a guest
// that removed the file itself must not fail the sync.
// Refs: MGIT-90, MGIT-76, MGIT-168, ADR-011
func removeForGuest(guest *treefs.Tree, rel string) error {
	if err := guest.Empty(rel); err != nil {
		return err
	}
	return guest.Remove(rel)
}

// copyInto delivers the staged entry at rel into the guest's tree IN PLACE,
// creating parent directories.
//
// WHY NOT WRITE-THEN-RENAME, the usual atomic idiom: the destination here is a
// virtiofs share the GUEST has mounted, and a rename swaps in a new inode
// underneath the guest's cached dentry. Measured on a real libkrun VM, a
// host-side rename made the file read as ENOENT inside the guest and stayed
// that way — the host tree was verifiably correct while the guest saw no file
// at all. Truncating and rewriting keeps the inode, so the guest's cached
// dentry stays valid and it observes the new content.
//
// The ordering guarantee rename would have given comes from the sandbox's sync
// lock instead: no exec runs while a sync is applying, so no command observes a
// partially written tree.
//
// A SYMLINK IS DELIVERED AS A SYMLINK (MGIT-165). staging preserves an
// in-tree link and BuildManifest records it by its target text, so the link is
// recreated with the same text, which is exactly what the manifest hashes.
//
// With create set the guest had nothing here when it was listed, so an entry
// that is here now is an error and keeps its content. Otherwise an entry the
// guest holds under this name is replaced unless it is a regular
// file. A link that is replaced gets a new inode, so a guest holding its old
// dentry sees ENOENT for the entry timeout (~5s on KVM virtio-fs, 0s on
// macOS) — the same residual removeForGuest documents, and for a link it is
// the right one: there is no content to keep stable, only a name.
// Refs: MGIT-71, MGIT-165, SEC-03, ADR-011
func copyInto(stagedTree string, guest *treefs.Tree, rel string, create bool) error {
	writeFile, writeLink := guest.WriteFile, guest.WriteLink
	if create {
		writeFile, writeLink = guest.CreateFile, guest.CreateLink
	}
	clean, err := treefs.Clean(rel)
	if err != nil {
		return err
	}
	src := filepath.Join(stagedTree, filepath.FromSlash(clean))
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return writeLink(rel, target)
	}
	in, err := os.Open(src) //nolint:gosec // src is inside the host-owned staged tree
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	return writeFile(rel, in, info.Mode().Perm())
}

// RecordChange applies one verified guest commit entry to the in-memory
// common version. Use the same hash domain as entryFor, including for links.
func (m Manifest) RecordChange(path string, mode model.FileDiffMode, data []byte, deleted bool) {
	if skipPath(path) {
		return
	}
	if deleted {
		delete(m, path)
		return
	}
	m[path] = committedEntry(mode, data)
}

// CanReplay permits a pending change to advance its parent version. An
// absent entry carries no known delivery, including after record recovery.
// Keep every other version: it may already be the landed version or a
// subsequent sync, even if the host has since committed another change.
func (m Manifest) CanReplay(path string, mode model.FileDiffMode, data []byte, parentExists bool) bool {
	entry, known := m[path]
	return !known || (parentExists && sameVersion(entry, committedEntry(mode, data)))
}

func committedEntry(mode model.FileDiffMode, data []byte) Entry {
	perm := os.FileMode(0600)
	switch mode {
	case model.FileModeExecutable:
		perm = 0700
	case model.FileModeSymlink:
		perm = os.ModeSymlink | 0777
		data = append([]byte("symlink:"), data...)
	}
	sum := sha256.Sum256(data)
	return Entry{Hash: hex.EncodeToString(sum[:]), Mode: perm}
}
