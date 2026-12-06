//go:build linux

package main

import (
	"bytes"
	"os"
	"strconv"
	"syscall"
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
	fi, err := os.Lstat(d) //nolint:gosec // G703: inspect only the mount explicitly supplied by the test operator.
	if err != nil {
		t.Fatal(err)
	}
	st := fi.Sys().(*syscall.Stat_t)
	args := append([]string{"--delivery", "readonly-copy", "--uid", strconv.Itoa(int(st.Uid) + 1), "--owner-uid", strconv.Itoa(int(st.Uid))}, sealArgs(d, int(st.Gid))...)
	changed := false
	chown := func(string, int, int) error { changed = true; return nil }
	var e bytes.Buffer
	code := reviewSealWith(args, &e, chown, func(string, int) error { return nil })
	if code != 0 || changed {
		t.Fatalf("exit %d, changed=%v: %s", code, changed, e.String())
	}
}
