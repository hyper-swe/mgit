package main

import (
	"log/slog"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/sandboxd/reviewsvc"
)

// reviewerIdentity is the uid and gid the daemon configures for the reviewer;
// zero means the review service's unprivileged default.
//
// A libkrun guest shares the composed base from the host. The daemon does not
// run as root and chowns nothing, so the guest sees the daemon user's ids on
// every file, and the base carries no permission for others: only a reviewer
// with those ids can enter it. Sharing the numeric id gives the reviewer
// nothing to write with, because the host side of the share is read-only, for
// guest root too. It stays an ordinary user in the guest.
//
// Id 0 is never handed out: a daemon running as root, or a root group, leaves
// that id at the default. Refs: FEAT-3.347.1.13
func reviewerIdentity(backend string, hostUID, hostGID int) (uid, gid int) {
	if backend != model.BackendLibkrun || hostUID <= 0 {
		return 0, 0
	}
	return hostUID, max(hostGID, 0)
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
	if backend == model.BackendLibkrun && hostUID == 0 && logger != nil {
		logger.Warn("this daemon runs as root: the reviewer keeps the unprivileged default identity, " +
			"which cannot enter a composed base that root owns")
	}
	return reviewsvc.RunnerConfig{Manager: manager, Backend: backend,
		ReviewerUID: uid, ReviewerGID: gid, Bindings: bindings}, nil
}
