package main

import (
	"log/slog"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/sandboxd/reviewsvc"
)

// reviewerIdentity is the uid and gid the daemon configures for the reviewer;
// zero means the review service's unprivileged default.
//
// A libkrun guest shares the composed base from the host, and the guest sees
// the host's ids on every file. The reviewer is a user of its own, never the
// daemon's, so it owns nothing it reads; it runs in the daemon's group, which
// is the group the base and the review's files grant read and search.
//
// A daemon running as root, with the root group, or already under the
// reviewer's id has no such identity to give and keeps the default, which
// cannot enter the base. Refs: FEAT-3.347.1.13
func reviewerIdentity(backend string, hostUID, hostGID int) (uid, gid int) {
	if backend != model.BackendLibkrun || hostUID <= 0 || hostGID <= 0 || hostUID == model.LibkrunReviewerUID {
		return 0, 0
	}
	return model.LibkrunReviewerUID, model.LibkrunReviewerGroup(hostGID)
}

// noReviewerIdentity says why a libkrun daemon on a host with numeric ids has
// no reviewer identity; empty when it has one or the question does not arise.
func noReviewerIdentity(backend string, hostUID, hostGID int) string {
	switch {
	case backend != model.BackendLibkrun || hostUID < 0:
		return ""
	case hostUID == 0:
		return "this daemon runs as root"
	case hostGID == 0:
		return "this daemon runs with the root group"
	case hostUID == model.LibkrunReviewerUID:
		return "this daemon already runs under the reviewer's id"
	}
	return ""
}

// reviewRunnerConfig builds what the review run verb needs on the selected
// backend. hostUID and hostGID are the ids of the daemon's own user.
func reviewRunnerConfig(manager model.SandboxManager, backend string, hostUID, hostGID, credFD int,
	credRef string, logger *slog.Logger) (reviewsvc.RunnerConfig, error) {
	uid, gid := reviewerIdentity(backend, hostUID, hostGID)
	bindings, err := reviewBindings(credFD, credRef, gid, logger)
	if err != nil {
		return reviewsvc.RunnerConfig{}, err
	}
	if why := noReviewerIdentity(backend, hostUID, hostGID); why != "" && logger != nil {
		logger.Warn(why + ": the reviewer keeps the unprivileged default identity, which cannot enter a composed base")
	}
	var delivery model.LeaseDelivery
	if source, ok := manager.(model.LeaseDeliveryDeclarer); ok && uid > 0 && gid > 0 {
		delivery = source.DeclaredLeaseDelivery()
	}
	return reviewsvc.RunnerConfig{Manager: manager, Backend: backend, LeaseDelivery: delivery,
		ReviewerUID: uid, ReviewerGID: gid, Bindings: bindings}, nil
}
