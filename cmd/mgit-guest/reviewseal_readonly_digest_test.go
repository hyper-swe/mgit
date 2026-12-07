package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// On a read-only copy the guest only verifies. A staged copy whose evidence
// changed after the host sealed it is refused on the digest itself, before the
// copy's shape, owner or read-only state are looked at, and nothing is chowned.
// Refs: FEAT-3.347.1.12
func TestReviewSeal_ReadonlyCopyRefusesChangedEvidenceOnTheDigest(t *testing.T) {
	d := lease(t)
	ev := filepath.Join(d, "evidence.json")
	if err := os.Chmod(ev, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ev, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	chowned := 0
	chown := func(string, int, int) error { chowned++; return nil }
	owned := func(string, int) error { return nil }
	var e bytes.Buffer
	args := append([]string{"--delivery", "readonly-copy", "--uid", "1001", "--owner-uid", "1000"}, sealArgs(d, 5)...)
	code := reviewSealWith(args, &e, chown, owned)
	if code != 1 || chowned != 0 {
		t.Fatalf("changed evidence on a read-only copy: exit %d, %d chowns: %s", code, chowned, e.String())
	}
	if !strings.Contains(e.String(), "the evidence is not the one the attestation names") {
		t.Fatalf("refused for another reason than the digest: %s", e.String())
	}
}

// A delivery mode the guest does not know is refused with a usage error, after
// the digest check and before anything is sealed: nothing is chowned and the
// lease is not treated as a launch image.
// Refs: FEAT-3.347.1.12.3
func TestReviewSeal_UnknownDeliveryIsRefusedAndSealsNothing(t *testing.T) {
	for _, mode := range []string{"", "readonly", "launch-image ", "READONLY-COPY"} {
		d := lease(t)
		chowned := 0
		chown := func(string, int, int) error { chowned++; return nil }
		owned := func(string, int) error { return nil }
		var e bytes.Buffer
		args := append([]string{"--delivery", mode}, sealArgs(d, 5)...)
		code := reviewSealWith(args, &e, chown, owned)
		if code != 2 || chowned != 0 || !strings.Contains(e.String(), "unknown lease delivery") {
			t.Fatalf("delivery %q: exit %d, %d chowns: %s", mode, code, chowned, e.String())
		}
	}
}
