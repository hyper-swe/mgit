package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"

	"github.com/hyper-swe/mgit/internal/model"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
	"github.com/hyper-swe/mgit/internal/store/gitref"
)

// committedFilesReader reads git's committed tree with contents, the HEAD
// commit id and the nested stores left out; production passes
// gitref.CommittedSnapshotFiles. Refs: MGIT-283
type committedFilesReader func(projectRoot string) (gitref.CommittedSnapshot, error)

// preparedForkBase is a new task's base before it has a parent. ok is false
// when the project has no readable git commit (no git, or an unborn HEAD):
// there is no committed tree to build from, and the caller keeps the mgit base
// as it is.
type preparedForkBase struct {
	ok          bool
	gitHead     string
	tree        string
	uncommitted []string
	skipped     []string
}

// prepareForkBase reads git's committed tree, compares the checkout with it and
// writes its objects. It moves no ref and registers nothing.
func (s *SyncService) prepareForkBase(_ context.Context) (*preparedForkBase, error) {
	snap, err := s.readCommittedFiles(s.repo.Root())
	if errors.Is(err, gitref.ErrNoGit) || errors.Is(err, gitref.ErrDetachedOrUnborn) {
		return &preparedForkBase{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read git's committed tree: %w", err)
	}
	committed := make(map[string]string, len(snap.Files))
	snapshot := make([]gitstore.SnapshotFile, 0, len(snap.Files))
	for _, f := range snap.Files {
		snapshot = append(snapshot, gitstore.SnapshotFile{Path: f.Path, Mode: f.Mode, Content: f.Content})
		if underNestedStore(s.repo.Root(), f.Path, snap.Skipped) {
			continue
		}
		committed[f.Path] = plumbing.ComputeHash(plumbing.BlobObject, f.Content).String()
	}
	uncommitted, err := s.repo.UncommittedAgainst(committed)
	if err != nil {
		return nil, fmt.Errorf("compare the checkout with git's committed tree: %w", err)
	}
	tree, err := s.commitStore.WriteSnapshotTree(snapshot)
	if err != nil {
		return nil, err
	}
	return &preparedForkBase{ok: true, gitHead: snap.Head, tree: tree,
		uncommitted: uncommitted, skipped: snap.Skipped}, nil
}

// finishForkBase records the prepared tree on the current base. The caller
// holds the repo lock, so the base cannot move before the branch is created.
func (s *SyncService) finishForkBase(p *preparedForkBase) (base string, uncommitted, skipped []string, ok bool, err error) {
	if !p.ok {
		return "", nil, nil, false, nil
	}
	parent, err := s.repo.Head()
	if err != nil {
		return "", nil, nil, false, fmt.Errorf("resolve the base: %w", err)
	}
	c := &model.Commit{
		AgentID: model.SyncAgentID,
		Message: fmt.Sprintf("[mgit-sync] task fork base: git %s's committed tree", short(p.gitHead)),
	}
	if base, err = s.commitStore.CreateDetachedCommitForTree(c, parent, p.tree); err != nil {
		return "", nil, nil, false, err
	}
	return base, p.uncommitted, p.skipped, true, nil
}

// CommittedForkBase builds a NEW task's fork-base from git's committed tree
// and reports the checkout's uncommitted paths, which it leaves out.
//
// A task's base used to be the checkout's LOCAL working state (ADR-008 §2), so
// creating a worktree absorbed uncommitted, possibly private, files into the
// base, a consumer that landed the task's tree landed them, and `mgit status`
// in the main checkout then read clean (MGIT-283). The base is now a commit
// whose tree is exactly what git has committed at the local HEAD — unpushed
// commits included — parented on the current base so history stays connected,
// and created without moving any branch: the main checkout's branch is left
// where it was, so its uncommitted work stays visible as uncommitted.
//
// A `.mgit` folder committed below the root is another store's data, not the
// project's content: it is left out of the base, and skipped names each such
// folder once so the caller can say so. A file committed beside it stays in the
// base, and is not compared with the checkout, whose walk passes over the whole
// folder that holds a nested store.
//
// It is two steps in one, for a caller that holds the lock throughout. Add
// runs them apart so that only the second needs the repo lock:
// prepareForkBase does the work that grows with the project's size, and
// finishForkBase reads the current base and records the commit on it.
// Refs: MGIT-120, MGIT-283, ADR-008 §2
func (s *SyncService) CommittedForkBase(ctx context.Context) (base string, uncommitted, skipped []string, ok bool, err error) {
	p, err := s.prepareForkBase(ctx)
	if err != nil {
		return "", nil, nil, false, err
	}
	return s.finishForkBase(p)
}

// underNestedStore reports whether path lies in a folder whose checkout holds
// one of the skipped nested stores. The checkout's walk passes over that whole
// folder, so a committed file there has no on-disk counterpart to compare with
// and must not read as missing. A folder whose store is not on disk (a fresh
// clone) is walked as usual and compared as usual.
func underNestedStore(root, path string, skipped []string) bool {
	for _, store := range skipped {
		holder := strings.TrimSuffix(store, "/.mgit")
		if !strings.HasPrefix(path, holder+"/") {
			continue
		}
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(store))); err == nil {
			return true
		}
	}
	return false
}

// UncommittedNow reports the checkout's paths git has not committed, without
// changing anything: what --include-uncommitted is about to capture. Empty
// when the project has no readable git commit. Refs: MGIT-283
func (s *SyncService) UncommittedNow(_ context.Context) ([]string, error) {
	committed, err := s.readCommitted(s.repo.Root())
	if errors.Is(err, gitref.ErrNoGit) || errors.Is(err, gitref.ErrDetachedOrUnborn) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read git's committed tree: %w", err)
	}
	return s.repo.UncommittedAgainst(committed)
}

// withCommittedFilesReader overrides the committed-tree reader (test seam).
// Refs: MGIT-283
func (s *SyncService) withCommittedFilesReader(r committedFilesReader) *SyncService {
	s.readCommittedFiles = r
	return s
}
