//go:build linux

package main

import (
	"bytes"
	"os"
	"testing"
)

// The read-only mount itself, not a stand-in: with MGIT_TEST_RDONLY_LEASE set
// to a lease the host sealed, on a mount the box makes read-only, the seal
// accepts it and changes nothing (a change would fail with EROFS). Without the
// variable there is no such mount to test and the test says so.
func TestReviewSeal_OnARealReadOnlyMountVerifiesAndChangesNothing(t *testing.T) {
	d := os.Getenv("MGIT_TEST_RDONLY_LEASE")
	if d == "" {
		t.Skip("MGIT_TEST_RDONLY_LEASE is not set: needs a read-only mount holding a sealed lease (run by the box script)")
	}
	if !isReadOnlyMount(d) {
		t.Fatalf("%s is not on a read-only mount", d)
	}
	changed := false
	chown := func(string, int, int) error { changed = true; return nil }
	var e bytes.Buffer
	code := reviewSealWith(sealArgs(d, 5), &e, chown, func(string, int) error { return nil })
	if code != 0 || changed {
		t.Fatalf("exit %d, changed=%v: %s", code, changed, e.String())
	}
}
