package service

import (
	"context"
	"fmt"

	gitstore "github.com/hyper-swe/mgit/internal/store/git"
	"github.com/hyper-swe/mgit/internal/store/index"
)

// DefaultGCPackThreshold is the loose-object count above which a normal
// (non-aggressive) gc will pack objects into a packfile.
// Refs: FR-8.4, FR-13.2, MGIT-4.2.11
const DefaultGCPackThreshold = 1000

// GCRequest holds the parameters for a garbage-collection run.
// Refs: MGIT-4.2.11
type GCRequest struct {
	Aggressive    bool
	PackThreshold int
	AutoTriggered bool
}

// GCResult reports the outcome of a gc run, suitable for JSON output.
// Refs: MGIT-4.2.11
type GCResult struct {
	LooseBefore   int    `json:"loose_objects_before"`
	LooseAfter    int    `json:"loose_objects_after"`
	BytesBefore   int64  `json:"bytes_before"`
	BytesAfter    int64  `json:"bytes_after"`
	BytesSaved    int64  `json:"bytes_saved"`
	Packed        bool   `json:"packed"`
	Aggressive    bool   `json:"aggressive"`
	AutoTriggered bool   `json:"auto_triggered"`
	Status        string `json:"status"`
	// KeptRefs counts the refs written for recorded commits that no branch
	// leads to any more.
	KeptRefs int `json:"kept_refs"`
	// Incomplete counts recorded commits that cannot be packed, because a part of
	// them is not in the store, or because they hold a link or a submodule. While
	// there is one, only old packs that the new one replaces in full are deleted.
	Incomplete int `json:"incomplete_commits"`
}

// GCService runs garbage collection on the underlying object store.
// Refs: FR-8.4, FR-13.2, MGIT-4.2.11
type GCService struct {
	store   *gitstore.GCStore
	records *index.Store
}

// NewGCService creates a GCService over the given object store. It keeps every
// commit that records names (FR-12).
func NewGCService(store *gitstore.GCStore, records *index.Store) *GCService {
	return &GCService{store: store, records: records}
}

// Run executes a garbage collection pass.
//
// Behavior:
//   - If req.Aggressive is true, loose objects are packed unconditionally.
//   - Otherwise, packing happens only when the loose object count exceeds
//     req.PackThreshold (default DefaultGCPackThreshold).
//   - If neither condition is met, the operation is a no-op and the
//     status is "no-op".
//
// Refs: FR-8.4
func (s *GCService) Run(ctx context.Context, req GCRequest) (*GCResult, error) {
	threshold := req.PackThreshold
	if threshold <= 0 {
		threshold = DefaultGCPackThreshold
	}

	looseBefore, err := s.store.LooseObjectCount(ctx)
	if err != nil {
		return nil, fmt.Errorf("gc: count loose: %w", err)
	}
	bytesBefore, err := s.store.ObjectsDirSize(ctx)
	if err != nil {
		return nil, fmt.Errorf("gc: size before: %w", err)
	}

	result := &GCResult{
		LooseBefore:   looseBefore,
		BytesBefore:   bytesBefore,
		Aggressive:    req.Aggressive,
		AutoTriggered: req.AutoTriggered,
	}

	shouldPack := req.Aggressive || looseBefore > threshold
	if !shouldPack {
		result.LooseAfter = looseBefore
		result.BytesAfter = bytesBefore
		result.Status = "no-op"
		return result, nil
	}

	if err := s.pack(ctx, req, result); err != nil {
		return nil, err
	}

	looseAfter, err := s.store.LooseObjectCount(ctx)
	if err != nil {
		return nil, fmt.Errorf("gc: count loose after: %w", err)
	}
	bytesAfter, err := s.store.ObjectsDirSize(ctx)
	if err != nil {
		return nil, fmt.Errorf("gc: size after: %w", err)
	}

	result.LooseAfter = looseAfter
	result.BytesAfter = bytesAfter
	result.BytesSaved = bytesBefore - bytesAfter
	result.Packed = true
	result.Status = "packed"
	if result.AutoTriggered {
		result.Status = "packed (auto)"
	}
	return result, nil
}

// pack gives the recorded commits that no branch leads to a ref of their own,
// and then packs. Packing deletes the old packs and with them what no ref
// reaches, so the order matters. Refs: FR-12, FR-13.2
func (s *GCService) pack(ctx context.Context, req GCRequest, result *GCResult) error {
	recorded, err := s.records.RecordedCommits(ctx)
	if err != nil {
		return fmt.Errorf("gc: %w", err)
	}
	kept, err := s.store.KeepRecorded(ctx, recorded)
	if err != nil {
		return fmt.Errorf("gc: %w", err)
	}
	result.KeptRefs, result.Incomplete = kept.Refs, len(kept.Incomplete)
	if len(kept.Incomplete) > 0 {
		err = s.store.PackKeepingOldPacks(ctx)
	} else {
		err = s.store.PackLooseObjects(ctx, req.Aggressive)
	}
	if err != nil {
		return fmt.Errorf("gc: pack: %w", err)
	}
	return nil
}
