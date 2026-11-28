package service

import (
	"context"
	"fmt"

	"github.com/hyper-swe/mgit/internal/model"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
	"github.com/hyper-swe/mgit/internal/store/gitref"
)

// ExactForkBase imports the selected local Git tree into the managed store.
// No ref moves until the caller is ready to bind a successful publication.
func (s *SyncService) ExactForkBase(ctx context.Context, oid string) (string, gitref.FrozenSnapshot, error) {
	snapshot, err := gitref.ExactSnapshot(s.repo.Root(), oid)
	if err != nil {
		return "", gitref.FrozenSnapshot{}, err
	}
	base, err := s.storeFrozenSnapshot(ctx, snapshot)
	if err != nil {
		return "", gitref.FrozenSnapshot{}, err
	}
	return base, snapshot, nil
}

func (s *SyncService) storeFrozenSnapshot(ctx context.Context, snap gitref.FrozenSnapshot) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	files := make([]gitstore.SnapshotFile, 0, len(snap.Files))
	for _, f := range snap.Files {
		files = append(files, gitstore.SnapshotFile{Path: f.Path, Mode: f.Mode, Content: f.Content})
	}
	parent, err := s.repo.Head()
	if err != nil {
		return "", err
	}
	base, err := s.commitStore.CreateDetachedCommit(&model.Commit{AgentID: model.SyncAgentID, Message: "[mgit-sync] frozen Git commit " + snap.Commit}, parent, files)
	if err != nil {
		return "", err
	}
	imported, err := s.commitStore.GetCommit(ctx, base)
	if err != nil {
		return "", err
	}
	if imported.TreeHash != snap.Tree {
		return "", fmt.Errorf("imported tree %s differs from source tree %s", imported.TreeHash, snap.Tree)
	}
	return base, nil
}
