package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hyper-swe/mgit/internal/sandboxd/staging"
)

// A review lease the way libkrun delivers it: the sandbox daemon stages the
// shared directory with staging.Build (the lease's files plus the private
// store laid in at <staged>/.mgit), and the guest then seals that directory.
// The seal must accept what the launch path itself produced.
func TestSealLease_AcceptsTheTreeTheLaunchStagesForAReviewGuest(t *testing.T) {
	lease := lease(t) // evidence.json and attestation.json, as the host seals them
	store := filepath.Join(t.TempDir(), "private-store")
	if err := os.Mkdir(store, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, "HEAD"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(t.TempDir(), "worktree-staging")
	if err := staging.Build(lease, store, staged); err != nil {
		t.Fatalf("the launch could not stage the lease: %v", err)
	}
	err := sealLease(staged, 4242, func(string, int, int) error { return nil })
	if err != nil {
		t.Fatalf("the seal refuses the tree the launch staged: %v", err)
	}
}
