package main

import (
	"log/slog"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/sandboxd/reviewsvc"
)

// reviewRunnerConfig builds what the review run verb needs on the selected
// backend. hostUID and hostGID are the ids of the daemon's own user.
func reviewRunnerConfig(manager model.SandboxManager, backend string, hostUID, hostGID, credFD int,
	credRef string, logger *slog.Logger) (reviewsvc.RunnerConfig, error) {
	bindings, err := reviewBindings(credFD, credRef, logger)
	if err != nil {
		return reviewsvc.RunnerConfig{}, err
	}
	return reviewsvc.RunnerConfig{Manager: manager, Backend: backend, Bindings: bindings}, nil
}
