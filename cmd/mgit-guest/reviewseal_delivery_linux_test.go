//go:build linux

package main

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"testing"
)

// A declared read-only copy on a writable test filesystem is a delivery
// failure (exit 1), not an unrecognized CLI argument (exit 2). The guest
// must not try to repair the host's lease by changing its ownership.
func TestReviewSealRejectsWritableDeliveryWithoutChangingOwner(t *testing.T) {
	dir := sealedCopyFixture(t)
	gid := os.Getegid()
	if gid == 0 {
		t.Skip("positive reviewer group required")
	}
	args := append([]string{"--delivery", "readonly-copy", "--uid", strconv.Itoa(os.Geteuid() + 1), "--owner-uid", strconv.Itoa(os.Geteuid())}, sealArgs(dir, gid)...)
	var diagnostic bytes.Buffer
	change := func(string, int, int) error { t.Fatal("changed owner of delivered lease"); return nil }
	code := reviewSealWith(args, &diagnostic, change, func(string, int) error { return nil })
	deliveryRefused := strings.Contains(diagnostic.String(), "cannot confirm read-only delivery") || strings.Contains(diagnostic.String(), "the delivered lease is writable")
	if code != 1 || !deliveryRefused {
		t.Fatalf("want delivery refusal (1), got %d: %s", code, diagnostic.String())
	}
}
