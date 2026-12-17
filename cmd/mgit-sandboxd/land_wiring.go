package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/hyper-swe/mgit/internal/sandboxd"
	"github.com/hyper-swe/mgit/internal/sandboxd/attest"
	"github.com/hyper-swe/mgit/internal/sandboxd/backend/microvm"
	"github.com/hyper-swe/mgit/internal/sandboxd/land"
	"github.com/hyper-swe/mgit/internal/service"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
	"github.com/hyper-swe/mgit/internal/store/index"
)

// buildLandService wires the control-plane land path and returns it behind
// the daemon's SandboxLander seam. It opens the host shared repository and
// the main task_commits index (derived from the host config root:
// <repo>/.mgit/sandbox -> <repo>), loads or first-generates the host
// attestation key, and assembles the verified LandOrchestrator + LandService.
// The daemon holds ONLY the returned lander; the persister and stores are
// reachable solely through the orchestrator (SEC-01 no-bypass). The single
// peer-authorized read closes the SEC-06 refetch window. A returned closer
// releases the repo + index this opens.
//
// The land transport (landDialer) is the active backend's host LAND dialer,
// chosen by the build-tagged backend selection (firecracker on Linux, vzf on
// macOS) and passed in behind the microvm.GuestDialer seam, so this wiring is
// backend-agnostic and the land channel is unchanged. A nil dialer is a hard
// error: land cannot be served without a transport into the guest.
// Refs: MGIT-11.10.10, MGIT-13.1.1, SEC-01, SEC-06, SEC-10
// landWiring carries the land-path wiring inputs (a struct, not a long
// parameter list, to stay within the parameter-count limit and to group the
// concurrency/memory-budget knobs with the rest of the wiring).
type landWiring struct {
	hostRoot, repoRoot string
	landDialer         microvm.GuestDialer
	resolver           service.SandboxResolver
	events             service.SandboxEventAppender
	policy             service.SandboxPolicyReader
	peerBinder         *sandboxd.PeerBinder
	// maxConcurrentLands caps concurrent in-flight lands; maxPoolBytes is the
	// per-pool host buffer ceiling. Together they document the worst-case host
	// memory budget (cap x per-pool). Zero selects the safe default. Refs: MGIT-11.13.5
	maxConcurrentLands int
	maxPoolBytes       int64
	clock              func() time.Time
	logger             *slog.Logger
}

func buildLandService(w landWiring) (sandboxd.SandboxLander, func() error, error) {
	if w.landDialer == nil {
		return nil, nil, fmt.Errorf("land transport unavailable: no guest land dialer for the active backend")
	}
	repoRoot := w.repoRoot
	if repoRoot == "" {
		// Fallback for callers that do not pass the repo root explicitly:
		// recover it from the conventional <repo>/.mgit/sandbox host root.
		repoRoot = filepath.Dir(filepath.Dir(w.hostRoot))
	}
	repo, err := gitstore.Open(repoRoot, w.clock)
	if err != nil {
		return nil, nil, fmt.Errorf("open host repo %s: %w", repoRoot, err)
	}
	mainIdx, err := index.New(filepath.Join(repoRoot, ".mgit", "index.db"), w.clock)
	if err != nil {
		_ = repo.Close()
		return nil, nil, fmt.Errorf("open host index: %w", err)
	}
	closer := func() error { return errors.Join(mainIdx.Close(), repo.Close()) }

	attestor, err := loadOrGenerateAttestor(w.hostRoot, w.clock, w.logger)
	if err != nil {
		_ = closer()
		return nil, nil, err
	}

	// The Lander is the ONLY shared-store writer on the land path; it is
	// reachable only through the orchestrator below.
	projection := &landProjection{repoRoot: repoRoot, resolver: w.resolver, idx: mainIdx, clock: w.clock}
	lander := land.NewLander(
		land.NewStoreImporter(repo),
		mainIdx, // *index.Store satisfies land.CommitAppender (AppendTaskCommits)
		lockedProjection{projection},
	)
	parents := land.NewPoolAwareParentResolver(land.NewHostParentTreeResolver(repo))
	// The per-pool ceiling is the single enforcement point for one pool's host
	// buffer (the LandChannel reads at most this many bytes; DecodeObjects
	// re-enforces it). An operator override widens or narrows it from the
	// default; the concurrency cap below multiplies it into the host budget.
	poolLimits := land.DefaultLimits()
	if w.maxPoolBytes > 0 {
		poolLimits.MaxTotalBytes = w.maxPoolBytes
	}
	// The land transport is the active backend's host LAND dialer: the
	// firecracker per-VM vsock socket on Linux/KVM (pure host I/O), or the vzf
	// VZVirtioSocketDevice.Connect on the live VM on macOS. Both satisfy
	// microvm.GuestDialer, so the land channel is identical across backends.
	channel := sandboxd.NewLandChannel(w.peerBinder, w.landDialer, poolLimits, w.logger)

	orch, err := service.NewLandOrchestrator(channel, attestor, guardedLandPersister{lander, projection}, parents, w.events, w.policy, poolLimits, w.clock)
	if err != nil {
		_ = closer()
		return nil, nil, fmt.Errorf("wire land orchestrator: %w", err)
	}
	// The concurrency cap + per-pool ceiling bound the aggregate buffered RAM
	// (cap x per-pool). The service logs the effective budget at construction
	// and the per-sandbox single-flight coalesces concurrent triggers (F7).
	// Refs: MGIT-11.13.5, MGIT-11.10.11
	landSvc, err := service.NewLandService(w.resolver, channel, mainIdx, parents, attestor, orch, w.policy,
		service.WithLandLimits(service.LandLimits{
			MaxConcurrentLands: w.maxConcurrentLands,
			MaxPoolBytes:       poolLimits.MaxTotalBytes,
		}),
		service.WithLandLogger(w.logger),
	)
	if err != nil {
		_ = closer()
		return nil, nil, fmt.Errorf("wire land service: %w", err)
	}
	return landAdapter{svc: landSvc, projection: projection}, closer, nil
}

// landAdapter adapts service.LandService's result to the daemon's
// SandboxLander contract.
type landSummaryService interface {
	Land(context.Context, string) (*service.LandSummary, error)
}

type landAdapter struct {
	svc        landSummaryService
	projection *landProjection
}

// Land routes a task land through the verified land service.
func (a landAdapter) Land(ctx context.Context, taskID string) (int, string, error) {
	s, err := a.svc.Land(ctx, taskID)
	if err != nil {
		return 0, "", err
	}
	if err := a.projection.Check(ctx, taskID); err != nil {
		return 0, "", fmt.Errorf("sandbox land: %w", err)
	}
	return s.Commits, s.Branch, nil
}

// loadOrGenerateAttestor loads the host attestation key, generating it once
// (host-side, 0600, never in a guest) when absent so the land path is
// self-bootstrapping on first use. The same service both issues attestations
// (host-side, SEC-01) and verifies them on the land gate. Refs: FR-17.6, FR-17.38, SEC-01
func loadOrGenerateAttestor(hostRoot string, clock func() time.Time, logger *slog.Logger) (*attest.Service, error) {
	if s, err := attest.NewService(hostRoot, clock); err == nil {
		return s, nil
	}
	if err := attest.GenerateKey(context.Background(), hostRoot, slogKeyAuditor{logger: logger}); err != nil {
		return nil, fmt.Errorf("generate attestation key: %w", err)
	}
	s, err := attest.NewService(hostRoot, clock)
	if err != nil {
		return nil, fmt.Errorf("load attestation key after generate: %w", err)
	}
	return s, nil
}

// slogKeyAuditor records attestation-key lifecycle events in the daemon log.
type slogKeyAuditor struct{ logger *slog.Logger }

// RecordKeyChange logs one attestation-key change.
func (a slogKeyAuditor) RecordKeyChange(_ context.Context, detail string) error {
	a.logger.Warn("attestation key changed", "event", "attestation_key", "detail", detail)
	return nil
}

// The operation lock spans object import, append + pending intent, native
// publication/read-back and final delivery. The inner brancher must not take
// the same non-reentrant lock a second time.
type guardedLandPersister struct {
	service.LandPersister
	projection *landProjection
}

func (p guardedLandPersister) Land(ctx context.Context, task string, pool []land.Object, commits []land.LandedCommit) error {
	return p.projection.guardPublication(ctx, task, func(ctx context.Context) error { return p.LandPersister.Land(ctx, task, pool, commits) })
}

type lockedProjection struct{ p *landProjection }

func (p lockedProjection) FastForward(ctx context.Context, task, tip string) error {
	return p.p.fastForwardLocked(ctx, task, tip)
}
