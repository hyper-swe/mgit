package main

import (
	"path/filepath"
	"testing"

	"github.com/hyper-swe/mgit/internal/sandboxd/staging"
)

// A review lease the way libkrun delivers it: the sandbox daemon stages the
// shared directory with staging.Build (the lease's files plus the private
// store laid in at <staged>/.mgit), and the guest then seals that directory.
// The seal must accept what the launch path itself produced for a review guest:
// the lease's own files, with no private store laid in.
func TestSealLease_AcceptsTheTreeTheLaunchStagesForAReviewGuest(t *testing.T) {
	lease := lease(t) // evidence.json and attestation.json, as the host seals them
	staged := filepath.Join(t.TempDir(), "worktree-staging")
	if err := staging.BuildFilesOnly(lease, staged); err != nil {
		t.Fatalf("the launch could not stage the lease: %v", err)
	}
	err := sealLease(staged, 4242, func(string, int, int) error { return nil })
	if err != nil {
		t.Fatalf("the seal refuses the tree the launch staged: %v", err)
	}
}
