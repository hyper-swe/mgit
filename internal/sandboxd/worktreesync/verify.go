package worktreesync

import (
	"fmt"
	"sort"
	"strings"
)

// How a planned path can be wrong when it is read back. VerifyDelivery names
// each path with one of these, and the refusal's advice follows from them.
const (
	foundAbsent       = " (absent)"
	foundStillPresent = " (still present)"
	foundStale        = " (stale content)"
	foundMode         = " (mode "
)

// maxNamedUndelivered bounds how many paths a failure names before counting
// the rest, so the refusal stays readable.
const maxNamedUndelivered = 10

// VerifyDelivery reads the applied plan back and refuses a sync that did not
// actually land in the guest's tree.
//
// THE FAILURE THIS EXISTS FOR. Sync reported success while the guest tree
// lacked a created file, and mgit had no idea: the drop was caught by a
// consumer's stale-copy check ONE LAYER UP (MGIT-164). A substrate that
// reports work it did not do is worse than one that fails, because an agent
// then builds against a tree missing its own changes and everything derived
// from it inherits the error silently.
//
// It does not depend on knowing WHY an operation was dropped, which is the
// point: the root cause of that instance is still unreproduced, and this turns
// the whole CLASS from silent into loud regardless. The report is about what
// the guest can now READ, not about what the host intended.
//
// Only planned paths are checked. A guest is entitled to its own files, and
// policing paths outside the plan would refuse syncs over work the guest
// legitimately created. Refs: MGIT-164, MGIT-76
func VerifyDelivery(plan Plan, intended, actual Manifest) error {
	var missing []string

	for _, path := range plan.Update {
		want, planned := intended[path]
		if !planned {
			// The host no longer has it; the apply had nothing to write. Not a
			// delivery failure, and not this check's business.
			continue
		}
		got, present := actual[path]
		if !present {
			missing = append(missing, path+foundAbsent)
			continue
		}
		if got.Hash != want.Hash {
			missing = append(missing, path+foundStale)
			continue
		}
		if got.Mode != want.Mode {
			// An executable bit is a real edit — the same reason Entry carries
			// the mode at all.
			missing = append(missing, fmt.Sprintf("%s%s%v, expected %v)", path, foundMode, got.Mode, want.Mode))
		}
	}
	for _, path := range plan.Delete {
		if _, present := actual[path]; present {
			missing = append(missing, path+foundStillPresent)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	sort.Strings(missing)
	return &UndeliveredError{Paths: missing}
}

// UndeliveredError reports a sync whose plan did not reach the guest.
type UndeliveredError struct {
	Paths []string
}

// Error names what the guest cannot read, which is the fact a caller needs —
// not what the host meant to send. The read-back shows how each path is wrong,
// not why, so the advice lists the causes each way leaves open. Refs: MGIT-186
func (e *UndeliveredError) Error() string {
	shown := e.Paths
	more := ""
	if len(shown) > maxNamedUndelivered {
		more = fmt.Sprintf(" (and %d more)", len(shown)-maxNamedUndelivered)
		shown = shown[:maxNamedUndelivered]
	}
	return fmt.Sprintf(
		"worktree sync: the guest's tree does not contain what was just synced into it: %s%s. "+
			"Nothing is reported as delivered, because it was not. The host worktree is unchanged "+
			"and safe; re-run the sync. If it fails the same way, the read-back does not show why, "+
			"and these are open: %s",
		strings.Join(shown, ", "), more, strings.Join(openCauses(e.Paths), "; "))
}

// openCauses lists, for each way the named paths are wrong, what could have
// made them so. It reads every path, including those the message only counts.
func openCauses(paths []string) []string {
	var gone, stale, mode bool
	for _, path := range paths {
		switch {
		case strings.HasSuffix(path, foundAbsent), strings.HasSuffix(path, foundStillPresent):
			gone = true
		case strings.HasSuffix(path, foundStale):
			stale = true
		case strings.Contains(path, foundMode):
			mode = true
		}
	}
	var causes []string
	if gone {
		causes = append(causes, "for a path that is absent or still present, the tree that was written may not "+
			"be the tree the guest mounts, or the guest may have removed or recreated the path during the apply")
	}
	if stale {
		causes = append(causes, "for stale content, what was staged and what the guest holds may be different "+
			"kinds of entry, such as a link and a file, or the guest may have rewritten the file during the apply")
	}
	if mode {
		causes = append(causes, "for a wrong mode, the destination's umask or filesystem may have dropped mode bits")
	}
	return causes
}
