// Package worktreesync propagates HOST worktree changes into a running
// sandbox's staged copy, without a live mount and without destroying guest
// work.
//
// WHY A COPY AT ALL. The guest's worktree is a staged copy, and it stays one:
// a live virtiofs share cannot host-side exclude an in-worktree .git/.mgit,
// rebind .mgit to the sandbox-local store, or reject an escaping symlink
// before the guest follows it — so it cannot fail closed (ADR-005, ADR-011,
// the "copy vs. live" note in vzf/hypervisor_darwin.go). Every byte that
// crosses therefore goes through internal/sandboxd/staging's invariants,
// enforced host-side before the guest can act on them.
//
// WHAT THIS PACKAGE DECIDES. Given three views of the tree — the last version
// both sides had, what the host HAS now, and what the GUEST currently has —
// it computes which paths may be updated, which deleted, and which are
// conflicts. That decision is backend-independent; only applying it differs
// (a host-side directory write where the guest's worktree is a shared host
// directory, a guest-mediated push where it is a block image).
//
// Refs: MGIT-71, MGIT-76, FR-17.40, SEC-03, ADR-005, ADR-011
package worktreesync

import (
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	"github.com/hyper-swe/mgit/internal/store/gittree"
)

// Entry is one path's identity in a tree: content hash plus mode. The mode
// participates because an executable bit is a real edit.
type Entry struct {
	Hash string
	Mode fs.FileMode
}

// Manifest maps worktree-relative paths to their identity. Directories are not
// listed; they are implied by their files.
type Manifest map[string]Entry

// Reason says why a path could not be synced, so a refusal names something a
// caller can act on rather than "conflict".
type Reason string

const (
	// ReasonModifiedInGuest is set when the guest changed a path the host also
	// changed (or deleted). Landing the guest's work, or --force, resolves it.
	ReasonModifiedInGuest Reason = "modified in the guest since it was delivered"
	// ReasonCreatedInGuest is set when the host added a path the guest
	// independently created. Overwriting would destroy guest work that was
	// never delivered.
	ReasonCreatedInGuest Reason = "created in the guest; the host now has a file of the same name"

	// The reasons below are about where a path leads in the guest's tree, not
	// about its content, so --force does not resolve them.

	// ReasonFolderReplaced is set when a folder of the path is a link or a
	// file in the guest.
	ReasonFolderReplaced Reason = "a folder of this path is not a folder in the guest; --force does not change this"
	// ReasonFolderInGuest is set when the guest has a folder with content where
	// the host has a file or a link.
	ReasonFolderInGuest Reason = "the guest has a folder with content under this name; --force does not change this"
	// ReasonNotListed is set when the guest's tree holds an entry its listing
	// does not name: it was just made, or its name differs only in letter case.
	ReasonNotListed Reason = "the guest has another entry under this name, just made or spelled differently; --force does not change this"
	// ReasonFolderSpelled is set when the guest's disk takes a folder of the path
	// for one that is spelled differently and holds content of the guest's own.
	ReasonFolderSpelled Reason = "the guest has a folder of this path under another spelling, with content of its own; --force does not change this"
)

// Conflict is one path the sync will not touch, and why.
type Conflict struct {
	Path   string
	Reason Reason
	// HostAbsent records that the host no longer has the path: honoring the
	// host under --force means deleting it, not delivering it. Without this
	// every conflict was promoted to an update, and a forced sync over a
	// host-deleted path died in Apply on a stat of the candidate tree.
	// Refs: MGIT-167
	HostAbsent bool
	// Fixed marks a conflict that --force does not override.
	Fixed bool
}

// Plan is the computed sync: an all-or-nothing set of updates and deletes, or
// the conflicts that block them.
type Plan struct {
	// Update are paths to write from the host's staged tree.
	Update []string
	// Delete are paths to remove from the guest's tree.
	Delete []string
	// Conflicts are paths that block the sync. When the plan was Forced they
	// are still listed — the overwritten paths belong in the audit record.
	Conflicts []Conflict

	// GuestOnly names kept guest files, not work to apply.
	GuestOnly []string
	// reconcile advances the record even if nothing needs copying.
	reconcile bool
	forced    bool
	// create holds the updates the guest's listing has no entry for. They are
	// created and never opened, so an entry made there meanwhile is kept.
	create map[string]bool
}

// Empty reports whether there is nothing to do.
func (p Plan) Empty() bool {
	return !p.reconcile && len(p.Update) == 0 && len(p.Delete) == 0 && len(p.Conflicts) == 0
}

// Blocked reports whether conflicts prevent this plan from being applied. A
// forced plan is blocked only by a conflict that force does not override.
func (p Plan) Blocked() bool {
	if !p.forced {
		return len(p.Conflicts) > 0
	}
	return hasFixed(p.Conflicts)
}

func hasFixed(conflicts []Conflict) bool {
	for _, c := range conflicts {
		if c.Fixed {
			return true
		}
	}
	return false
}

// Overridden lists the paths a forced plan overwrites despite guest-side
// changes. Empty unless the plan was forced and can be applied. Every one of
// these is audited:
// destroying un-landed work silently is the failure this package exists to
// avoid, and --force does not make it acceptable to do so unrecorded.
func (p Plan) Overridden() []string {
	if !p.forced || p.Blocked() {
		return nil
	}
	out := make([]string, 0, len(p.Conflicts))
	for _, c := range p.Conflicts {
		out = append(out, c.Path)
	}
	return out
}

// Forced returns a copy of the plan with its conflicts converted into updates
// (deletes stay deletes), keeping the conflict list for the audit record.
func (p Plan) Forced() Plan {
	out := Plan{Update: append([]string(nil), p.Update...), Delete: append([]string(nil), p.Delete...),
		Conflicts: p.Conflicts, GuestOnly: p.GuestOnly, reconcile: p.reconcile, forced: true, create: p.create}
	for _, c := range p.Conflicts {
		// A conflict is an update unless the host no longer has the path, in
		// which case honoring the host means deleting it. Refs: MGIT-167
		if c.HostAbsent {
			out.Delete = append(out.Delete, c.Path)
			continue
		}
		out.Update = append(out.Update, c.Path)
	}
	sort.Strings(out.Update)
	sort.Strings(out.Delete)
	return out
}

// sameVersion compares tracked content, not local read/write permissions.
// Links carry a digest of their target text. Check type separately because
// a regular file can contain the exact bytes used to hash a link.
func sameVersion(a, b Entry) bool {
	if a.Mode.Type() != b.Mode.Type() || a.Hash != b.Hash {
		return false
	}
	return a.Mode.IsRegular() && a.Mode&0100 == b.Mode&0100 || a.Mode.Type() == fs.ModeSymlink
}

// Compute compares each side with the last version both had. A host
// change can overwrite an untouched guest copy, but not a divergent edit.
// Equal independent changes need only a record update. Refs: ADR-011
func Compute(delivered, host, guest Manifest) Plan {
	plan := Plan{create: map[string]bool{}}
	for path, h := range host {
		if skipPath(path) {
			continue
		}
		d, known := delivered[path]
		g, present := guest[path]
		if known && d == h {
			continue
		}
		switch {
		case !present || (known && sameVersion(g, d)):
			plan.Update = append(plan.Update, path)
			if !present {
				plan.create[path] = true
			}
		case sameVersion(h, g):
			plan.reconcile = true
		case known && sameVersion(h, d):
			// Publication changed only host permissions. Keep the guest edit.
			continue
		case !known:
			plan.Conflicts = append(plan.Conflicts, Conflict{Path: path, Reason: ReasonCreatedInGuest})
		default:
			plan.Conflicts = append(plan.Conflicts, Conflict{Path: path, Reason: ReasonModifiedInGuest})
		}
	}
	for path, g := range guest {
		if skipPath(path) {
			continue
		}
		h, onHost := host[path]
		d, known := delivered[path]
		if (!onHost && !known) || (known && onHost && sameVersion(h, d) && !sameVersion(g, d)) {
			plan.GuestOnly = append(plan.GuestOnly, path)
		}
	}
	sort.Strings(plan.GuestOnly)
	plan.appendDeletes(delivered, host, guest)
	sort.Strings(plan.Update)
	sort.Strings(plan.Delete)
	sort.Slice(plan.Conflicts, func(i, j int) bool { return plan.Conflicts[i].Path < plan.Conflicts[j].Path })
	return plan
}

// appendDeletes classifies paths the host no longer has. Only paths the host
// once DELIVERED are candidates: anything else is guest-created and is never
// removed.
func (p *Plan) appendDeletes(delivered, host, guest Manifest) {
	for path, deliveredEntry := range delivered {
		if skipPath(path) {
			continue
		}
		if _, stillOnHost := host[path]; stillOnHost {
			continue
		}
		guestEntry, inGuest := guest[path]
		switch {
		case !inGuest:
			p.reconcile = true // forget the old identity before a guest recreation
		case !sameVersion(guestEntry, deliveredEntry):
			p.Conflicts = append(p.Conflicts, Conflict{Path: path, Reason: ReasonModifiedInGuest, HostAbsent: true})
		default:
			p.Delete = append(p.Delete, path)
		}
	}
}

// skipPath reports whether a path is out of sync's scope entirely.
//
// The guest commits INTO its private .mgit store and land carries those commits
// back out; a sync that overwrote it would destroy exactly the work the airlock
// exists to deliver. It is out of scope rather than a conflict: there is nothing
// for a caller to resolve. Refs: SEC-03, MGIT-71
func skipPath(path string) bool {
	// .git at the root is the repository the guest was given (FEAT-6.114.1):
	// the guest's own, never host content.
	// A name that some disk takes for one of the two counts as well.
	top, _, _ := strings.Cut(filepath.ToSlash(path), "/")
	return gittree.Reserved(top)
}
