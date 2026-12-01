package main

import (
	"bytes"
	"syscall"
	"testing"
)

// On a read-only share (libkrun delivers the lease that way) the host has
// already set the owner and the modes, and the guest can change nothing: every
// ownership change fails with EROFS. The guest step then has to verify what is
// there, not change it, so a lease the host sealed is accepted and the run goes
// on. Only the ownership change is injected here (the modes are set as the host
// sets them); the same limit applies to the mode change.
func TestReviewSeal_AcceptsALeaseTheHostAlreadySealedOnAReadOnlyShare(t *testing.T) {
	d := lease(t)
	sealedModes(t, d)
	readOnly := func(string, int, int) error { return syscall.EROFS }
	sealedByHost := func(string, int) error { return nil } // the owner check reads root:gid
	var e bytes.Buffer
	if code := reviewSealWith(sealArgs(d, 5), &e, readOnly, sealedByHost); code != 0 {
		t.Fatalf("a lease the host sealed is refused on a read-only share (exit %d): %s", code, e.String())
	}
}
