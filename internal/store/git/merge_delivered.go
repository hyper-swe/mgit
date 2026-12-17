package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/hyper-swe/mgit/internal/model"
)

// ProjectionConflictError identifies a host path that must be preserved before a
// verified sandbox tip can be published. Refs: MGIT-317
type ProjectionConflictError struct {
	Path         string
	TargetExists bool
	TargetMode   model.FileDiffMode
	LinkTarget   string
}

func (e *ProjectionConflictError) Error() string {
	return fmt.Sprintf("native projection would overwrite host changes at %s", e.Path)
}

// ProjectionDivergenceError preserves both histories instead of rewinding the
// host branch to a verified guest commit based on older history.
type ProjectionDivergenceError struct {
	HostTip, GuestBase string
}

func (e *ProjectionDivergenceError) Error() string {
	base := e.GuestBase
	if base == "" {
		base = "none"
	}
	return fmt.Sprintf("native projection refused: non-fast-forward (host tip %.8s, guest base %.8s)", e.HostTip, base)
}

// FastForwardDelivered allows host entries already equal to the verified target
// (the host-edit/sandbox-sync workflow), as well as entries still at the old
// HEAD. It never accepts a third version. Contents AND git modes are compared,
// all paths are checked before writes, and untracked collisions are checked
// even when ignored by Status. Caller holds the shared repository process lock.
// Refs: MGIT-317
func (m *MergeStore) FastForwardDelivered(ctx context.Context, branch, targetHash string) error {
	refName := plumbing.NewBranchReferenceName(branch)
	cur, err := m.repo.repo.Storer.Reference(refName)
	if err != nil {
		return fmt.Errorf("%w: %s", model.ErrBranchNotFound, branch)
	}
	if cur.Hash().String() != targetHash {
		ok, e := m.IsAncestor(ctx, cur.Hash().String(), targetHash)
		if e != nil {
			return e
		}
		if !ok {
			base, e := m.MergeBase(ctx, cur.Hash().String(), targetHash)
			if e != nil {
				return fmt.Errorf("native projection history: %w", e)
			}
			return &ProjectionDivergenceError{HostTip: cur.Hash().String(), GuestBase: base}
		}
	}
	current, err := m.repo.currentRef()
	if err != nil {
		return err
	}
	if current.Name() != refName {
		return fmt.Errorf("native projection view is not bound to branch %s", branch)
	}
	old, err := m.repo.headFiles()
	if err != nil {
		return err
	}
	commit, err := m.repo.repo.CommitObject(plumbing.NewHash(targetHash))
	if err != nil {
		return err
	}
	tree, err := commit.Tree()
	if err != nil {
		return err
	}
	target, err := flattenTree(m.repo.repo.Storer, tree)
	if err != nil {
		return err
	}
	staged, err := m.repo.stagedPaths()
	if err != nil {
		return err
	}
	if len(staged) > 0 {
		return m.projectionConflict(staged[0], target)
	}
	paths := make(map[string]bool, len(old)+len(target))
	for path := range old {
		paths[path] = true
	}
	for path := range target {
		paths[path] = true
	}
	generated, err := m.generatedPathSet()
	if err != nil {
		return err
	}
	keep := map[string][]byte{} // generated docs that drifted only inside mgit's block
	for path := range paths {
		if err := validateRelPath(path); err != nil {
			return err
		}
		if err := m.repo.projectionParents(path); err != nil {
			var conflict *ProjectionConflictError
			if errors.As(err, &conflict) {
				return m.projectionConflict(conflict.Path, target)
			}
			return err
		}
		before, was := old[path]
		after, want := target[path]
		content, mode, e := m.repo.workingFileContent(path)
		if errors.Is(e, os.ErrNotExist) {
			if !was || !want {
				continue
			}
			return m.projectionConflict(path, target)
		}
		if e != nil {
			return e
		}
		actual := blobEntry{hash: plumbing.ComputeHash(plumbing.BlobObject, content), mode: mode}
		if (was && actual == before) || (want && actual == after) {
			continue
		}
		if generated[path] && was && want && m.blockOnlyDrift(content, actual, before, after) {
			keep[path] = content
			continue
		}
		return m.projectionConflict(path, target)
	}
	if err := NewWorktreeStore(m.repo).materializeCommit(plumbing.NewHash(targetHash), old); err != nil {
		return err
	}
	// The block mgit wrote into the host doc is the current one; the content
	// outside it is identical in all three versions, so the host file is put
	// back exactly as it was. Refs: HSWE-45.2
	for path, content := range keep {
		abs := filepath.Join(m.repo.root, filepath.FromSlash(path))
		if err := os.WriteFile(abs, content, 0o600); err != nil { //nolint:gosec // path validated against root above
			return fmt.Errorf("native projection: keep generated %s: %w", path, err)
		}
	}
	return advanceBranchRefCAS(m.repo.repo.Storer, refName, plumbing.NewHash(targetHash), cur.Hash())
}

// projectionParents refuses a changed parent entry before either reading a
// descendant or materializing any path. Missing directories may be created;
// existing symlinks and non-directories are host conflicts, not destinations.
func (r *Repository) projectionParents(path string) error {
	parent := filepath.Dir(filepath.FromSlash(path))
	if parent == "." {
		return nil
	}
	relative := ""
	for _, part := range strings.Split(parent, string(filepath.Separator)) {
		relative = filepath.Join(relative, part)
		info, err := os.Lstat(filepath.Join(r.root, relative))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return &ProjectionConflictError{Path: filepath.ToSlash(relative)}
		}
	}
	return nil
}

func (m *MergeStore) projectionConflict(path string, target map[string]blobEntry) error {
	conflict := &ProjectionConflictError{Path: path}
	entry, ok := target[path]
	if !ok {
		return conflict
	}
	conflict.TargetExists = true
	switch entry.mode {
	case filemode.Executable:
		conflict.TargetMode = model.FileModeExecutable
	case filemode.Symlink:
		conflict.TargetMode = model.FileModeSymlink
		data, err := m.repo.blobContent(entry.hash)
		if err != nil {
			return err
		}
		if len(data) > 4096 || strings.IndexByte(string(data), 0) >= 0 {
			return fmt.Errorf("native projection refused: invalid symlink target at %s", path)
		}
		conflict.LinkTarget = string(data)
	}
	return conflict
}

// VerifyDelivered is read-only: publication is not authority until the native
// branch, tracked bytes, modes and staging have been read back. Untracked host
// work outside the delivered tree is not promoted or removed.
func (m *MergeStore) VerifyDelivered(_ context.Context, tip string) error {
	head, err := m.repo.Head()
	if err != nil {
		return err
	}
	if head != tip {
		return fmt.Errorf("native delivery read-back: expected %s, got %s", tip, head)
	}
	staged, err := m.repo.stagedPaths()
	if err != nil {
		return err
	}
	if len(staged) > 0 {
		return fmt.Errorf("native delivery read-back: staging is not empty")
	}
	files, err := m.repo.headFiles()
	if err != nil {
		return err
	}
	for path, want := range files {
		if err := m.repo.projectionParents(path); err != nil {
			return err
		}
		data, mode, err := m.repo.workingFileContent(path)
		if err != nil {
			return fmt.Errorf("native delivery read-back %s: %w", path, err)
		}
		actual := blobEntry{hash: plumbing.ComputeHash(plumbing.BlobObject, data), mode: mode}
		if actual != want {
			// Publication preserves the host-generated block. Still verify
			// the file type and every byte outside it against the landed tip.
			generated, err := m.generatedPathSet()
			if err != nil {
				return err
			}
			if generated[path] && m.blockOnlyDrift(data, actual, want, want) {
				continue
			}
			return fmt.Errorf("native delivery read-back mismatch at %s", path)
		}
	}
	return nil
}

// ProjectionRecoveryCheckpoint reads the current native entry, not the proposed
// guest tree. The caller must separately verify local content admission before
// offering commands which use it. It never writes or advances a reference.
func (r *Repository) ProjectionRecoveryCheckpoint(path string) (string, *ProjectionConflictError, error) {
	if err := validateRelPath(path); err != nil {
		return "", nil, err
	}
	head, err := r.Head()
	if err != nil {
		return "", nil, err
	}
	files, err := r.headFiles()
	if err != nil {
		return "", nil, err
	}
	entryErr := NewMergeStore(r).projectionConflict(path, files)
	var entry *ProjectionConflictError
	if !errors.As(entryErr, &entry) {
		return "", nil, entryErr
	}
	return head, entry, nil
}

// generatedPathSet reads the paths recorded as mgit-generated for the view's
// worktree, so a land can tell mgit's own docs from the user's files.
// Refs: HSWE-45.2
func (m *MergeStore) generatedPathSet() (map[string]bool, error) {
	paths, err := ReadGeneratedPaths(m.repo.root)
	if err != nil {
		return nil, err
	}
	set := make(map[string]bool, len(paths))
	for _, p := range paths {
		set[p] = true
	}
	return set, nil
}

// blockOnlyDrift reports whether a recorded generated doc differs from both
// the HEAD and the guest-tip versions only inside mgit's own generated block:
// the three versions must be regular files whose content outside the block is
// identical. Any difference outside the block (a user's own edit) is not drift
// and the land still refuses. Refs: HSWE-45.2
func (m *MergeStore) blockOnlyDrift(host []byte, actual, before, after blobEntry) bool {
	if actual.mode != filemode.Regular || before.mode != filemode.Regular || after.mode != filemode.Regular {
		return false
	}
	head, err := m.blobBytes(before.hash)
	if err != nil {
		return false
	}
	tip, err := m.blobBytes(after.hash)
	if err != nil {
		return false
	}
	outside := StripGeneratedBlock(host)
	return bytes.Equal(outside, StripGeneratedBlock(head)) && bytes.Equal(outside, StripGeneratedBlock(tip))
}

func (m *MergeStore) blobBytes(h plumbing.Hash) ([]byte, error) {
	blob, err := m.repo.repo.BlobObject(h)
	if err != nil {
		return nil, err
	}
	r, err := blob.Reader()
	if err != nil {
		return nil, err
	}
	defer r.Close() //nolint:errcheck // read-only blob reader
	return io.ReadAll(r)
}

// ParentCheck decides whether to replay a change given its first-parent
// entry. A missing entry is distinct from an empty file.
type ParentCheck func(path string, mode model.FileDiffMode, data []byte, exists bool) bool

// VisitLandedChanges reads only committed entries. A rename includes removal
// of the old path. The parent check runs before recording each change.
func (m *MergeStore) VisitLandedChanges(ctx context.Context, hash string, accept ParentCheck, visit func(string, model.FileDiffMode, []byte, bool)) error {
	obj, err := m.commitObject(hash)
	if err != nil {
		return err
	}
	var before map[string]blobEntry
	if len(obj.ParentHashes) > 0 {
		before, err = m.commitFiles(obj.ParentHashes[0].String())
		if err != nil {
			return err
		}
	}
	after, err := m.commitFiles(hash)
	if err != nil {
		return err
	}
	apply := func(path string, next blobEntry, deleted bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		prev, exists := before[path]
		if !deleted && exists && prev == next {
			return nil
		}
		if accept != nil {
			var data []byte
			if exists {
				prior, readErr := m.blobBytes(prev.hash)
				if readErr != nil {
					return readErr
				}
				data = prior
			}
			if !accept(path, diffModeFromGit(prev.mode), data, exists) {
				return nil
			}
		}
		if deleted {
			visit(path, model.FileModeRegular, nil, true)
			return nil
		}
		data, err := m.blobBytes(next.hash)
		if err != nil {
			return err
		}
		visit(path, diffModeFromGit(next.mode), data, false)
		return nil
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			if err := apply(path, blobEntry{}, true); err != nil {
				return err
			}
		}
	}
	for path, entry := range after {
		if err := apply(path, entry, false); err != nil {
			return err
		}
	}
	return nil
}
