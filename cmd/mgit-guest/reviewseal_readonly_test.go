package main

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func sharedReadOnly(t *testing.T, ro bool) {
	t.Helper()
	was := onReadOnlyShare
	onReadOnlyShare = func(string) bool { return ro }
	t.Cleanup(func() { onReadOnlyShare = was })
}

// On a read-only share (libkrun delivers the lease that way) the host has
// already set the owner and the modes, and the guest can change nothing: every
// ownership change fails with EROFS. The guest step then verifies what is
// there, so a lease the host sealed is accepted and the run goes on. Only the
// ownership change is injected here; the mode change is shown on a real
// read-only mount (reviewseal_rdonly_mount_linux_test.go).
func TestReviewSeal_AcceptsALeaseTheHostAlreadySealedOnAReadOnlyShare(t *testing.T) {
	d := lease(t)
	sealedModes(t, d)
	sharedReadOnly(t, true)
	changed := false
	readOnly := func(string, int, int) error { changed = true; return syscall.EROFS }
	sealedByHost := func(string, int) error { return nil } // the owner check reads root:gid
	var e bytes.Buffer
	if code := reviewSealWith(sealArgs(d, 5), &e, readOnly, sealedByHost); code != 0 {
		t.Fatalf("a lease the host sealed is refused on a read-only share (exit %d): %s", code, e.String())
	}
	if changed {
		t.Fatal("the guest tried to change a lease on a read-only share")
	}
}

// Verifying is not trusting: on a read-only share a lease the host did NOT seal
// (wrong owner, or modes the reviewer could write through) is still refused.
func TestReviewSeal_ARequiredStateOnAReadOnlyShareIsStillChecked(t *testing.T) {
	sharedReadOnly(t, true)
	noChange := func(string, int, int) error { t.Fatal("changed a read-only lease"); return nil }
	owner := func(string, int) error { return nil }

	d := lease(t) // modes as the host leaves them before the seal: not sealed
	var e bytes.Buffer
	if code := reviewSealWith(sealArgs(d, 5), &e, noChange, owner); code != 1 {
		t.Fatalf("an unsealed lease on a read-only share was accepted (exit %d)", code)
	}

	sealed := lease(t)
	sealedModes(t, sealed)
	notRoot := func(string, int) error { return syscall.EPERM }
	if code := reviewSealWith(sealArgs(sealed, 5), &e, noChange, notRoot); code != 1 {
		t.Fatalf("a lease with the wrong owner was accepted (exit %d)", code)
	}

	if err := os.Mkdir(filepath.Join(sealed, "extra"), 0o700); err != nil {
		t.Fatal(err)
	}
	if code := reviewSealWith(sealArgs(sealed, 5), &e, noChange, owner); code != 1 {
		t.Fatalf("a lease with a directory in it was accepted (exit %d)", code)
	}
}

// A block-image guest is not on a read-only share: it still changes the owner
// and the modes, and a change that fails is still a failure.
func TestReviewSeal_AFailedChangeOffAReadOnlyShareIsStillAFailure(t *testing.T) {
	d := lease(t)
	sealedModes(t, d)
	sharedReadOnly(t, false)
	readOnly := func(string, int, int) error { return syscall.EROFS }
	var e bytes.Buffer
	if code := reviewSealWith(sealArgs(d, 5), &e, readOnly, func(string, int) error { return nil }); code != 1 {
		t.Fatalf("a failed ownership change was accepted (exit %d)", code)
	}
}
