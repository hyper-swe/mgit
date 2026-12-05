//go:build linux

package main

import (
	"bytes"
	"os"
	"testing"
)

// A declared read-only copy on a writable test filesystem is a delivery
// failure (exit 1), not an unrecognized CLI argument (exit 2). The guest
// must not try to repair the host's lease by changing its ownership.
func TestReviewSealRejectsWritableDeliveryWithoutChangingOwner(t *testing.T) {
	dir := lease(t)
	sealedModes(t, dir)
	if err := os.Chmod(dir, 0o550); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	args := append([]string{"--delivery", "readonly-copy"}, sealArgs(dir, 5)...)
	var diagnostic bytes.Buffer
	change := func(string, int, int) error { t.Fatal("changed owner of delivered lease"); return nil }
	if code := reviewSealWith(args, &diagnostic, change, func(string, int) error { return nil }); code != 1 {
		t.Fatalf("want delivery refusal (1), got %d: %s", code, diagnostic.String())
	}
}
