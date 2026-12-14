package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/store/gitref"
	"github.com/hyper-swe/mgit/internal/store/index"
	"github.com/hyper-swe/mgit/internal/store/publish"
)

// AddExact is opt-in; unlike Add it never resyncs from the live checkout or
// attaches to an existing task branch.
func (s *WorktreeService) AddExact(ctx context.Context, o model.WorktreeAddOptions, oid string) (wt *model.WorktreeInfo, err error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	if o.Branch != "" || o.Base != "" || o.IncludeUncommitted {
		return nil, fmt.Errorf("exact commit requires a new task without other base or branch options")
	}
	dest, err := filepath.Abs(o.Path)
	if err != nil {
		return nil, err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(dest))
	if err != nil {
		return nil, err
	}
	dest = filepath.Join(parent, filepath.Base(dest))
	project, err := filepath.EvalSymlinks(s.repo.Root())
	if err != nil {
		return nil, err
	}
	if rel, e := filepath.Rel(project, dest); e == nil && (rel == "." || filepath.IsLocal(rel)) {
		return nil, fmt.Errorf("exact worktree destination must be outside the source checkout")
	}
	branch := model.TaskBranchName(o.TaskID)
	err = s.guard(func() error {
		pending, e := s.indexStore.PendingWorktree(ctx, dest, o.TaskID, branch)
		if e != nil {
			return e
		}
		if pending != nil {
			if pending.Path != dest || pending.Task != o.TaskID || !strings.EqualFold(pending.Commit, oid) {
				return fmt.Errorf("recovery required for reservation %s", pending.ID)
			}
			wt, e = s.completeExact(ctx, *pending, o.AgentID)
			return e
		}
		if _, e = os.Lstat(dest); !errors.Is(e, fs.ErrNotExist) {
			if e == nil {
				return model.ErrWorktreeExists
			}
			return e
		}
		if _, e = s.branch.GetBranch(ctx, branch); !errors.Is(e, model.ErrBranchNotFound) {
			if e == nil {
				return model.ErrBranchAlreadyExists
			}
			return e
		}
		if _, e = s.indexStore.GetBranch(ctx, branch); !errors.Is(e, model.ErrBranchNotFound) {
			if e == nil {
				return model.ErrBranchAlreadyExists
			}
			return e
		}
		base, snap, e := s.sync.ExactForkBase(ctx, oid)
		if e != nil {
			return e
		}
		stage, e := os.MkdirTemp(parent, ".mgit-publish-")
		if e != nil {
			return e
		}
		r := index.WorktreeReservation{ID: filepath.Base(stage), Stage: stage, Path: dest, Task: o.TaskID, Branch: branch, Base: base, Commit: snap.Commit, Tree: snap.Tree}
		if e = stageExact(stage, snap.Files); e != nil {
			return fmt.Errorf("stage %s: %w", stage, e)
		}
		if e := s.worktree.WriteWorktreeMarkerWithBase(stage, branch, o.TaskID, base); e != nil {
			return e
		}
		if e := os.WriteFile(filepath.Join(stage, ".mgit", "publication"), []byte(r.ID), 0600); e != nil {
			return e
		}
		if r.Identity, e = publish.Identity(stage); e != nil {
			return e
		}
		if r.Manifest, e = publicationManifest(stage); e != nil {
			return e
		}
		if e := s.indexStore.ReserveWorktree(ctx, r); e != nil {
			return e
		}
		wt, e = s.completeExact(ctx, r, o.AgentID)
		return e
	})
	return wt, err
}

func stageExact(stage string, files []gitref.CommittedFile) error {
	root, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, f := range files {
		name := filepath.FromSlash(f.Path)
		if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return err
		}
		if f.Mode == filemode.Symlink {
			if err := root.Symlink(string(f.Content), name); err != nil {
				return err
			}
			target, err := root.Readlink(name)
			if err != nil {
				return err
			}
			if target != string(f.Content) {
				return fmt.Errorf("link target mismatch: %s", name)
			}
			continue
		}
		mode := fs.FileMode(0644)
		if f.Mode == filemode.Executable {
			mode = 0755
		}
		w, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = w.Write(f.Content)
		if err == nil {
			err = w.Chmod(mode)
		}
		if err == nil {
			err = w.Sync()
		}
		cerr := w.Close()
		if err != nil {
			return err
		}
		if cerr != nil {
			return cerr
		}
		info, err := root.Lstat(name)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || (info.Mode()&0111 != 0) != (f.Mode == filemode.Executable) {
			return fmt.Errorf("unsupported file mode: %s", name)
		}
		data, err := root.ReadFile(name)
		if err != nil {
			return err
		}
		if !bytes.Equal(f.Content, data) {
			return fmt.Errorf("content mismatch: %s", name)
		}
	}
	return nil
}

// The manifest includes management files, links (without following them),
// empty directories, and exact permissions. Any discrepancy stops recovery.
func publicationManifest(path string) (string, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	digest := sha256.New()
	enc := json.NewEncoder(digest)
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		var data []byte
		switch {
		case info.IsDir():
		case info.Mode()&os.ModeSymlink != 0:
			var target string
			target, err = root.Readlink(filepath.FromSlash(name))
			data = []byte(target)
		case info.Mode().IsRegular():
			data, err = root.ReadFile(filepath.FromSlash(name))
		default:
			return fmt.Errorf("unexpected file type at %s", name)
		}
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		return enc.Encode([]string{name, info.Mode().String(), hex.EncodeToString(sum[:])})
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func (s *WorktreeService) completeExact(ctx context.Context, r index.WorktreeReservation, agent string) (*model.WorktreeInfo, error) {
	check := func(path string) error {
		id, err := publish.Identity(path)
		if err != nil {
			return err
		}
		if id != r.Identity {
			return fmt.Errorf("recovery required: directory identity changed at %s", path)
		}
		m, err := publicationManifest(path)
		if err != nil {
			return err
		}
		if m != r.Manifest {
			return fmt.Errorf("recovery required: publication changed at %s", path)
		}
		return nil
	}
	if _, err := os.Lstat(r.Stage); err == nil {
		if err := check(r.Stage); err != nil {
			return nil, err
		}
		if err := s.publishDirectory(r.Stage, r.Path); err != nil {
			if errors.Is(err, fs.ErrExist) {
				if e := s.indexStore.CancelWorktree(ctx, r); e != nil {
					return nil, e
				}
			}
			return nil, fmt.Errorf("publish %s: %w", r.Path, err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := check(r.Path); err != nil {
		return nil, err
	}
	existing, err := s.branch.GetBranch(ctx, r.Branch)
	switch {
	case errors.Is(err, model.ErrBranchNotFound):
		if _, err = s.branch.CreateBranchAt(ctx, r.Task, r.Base); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	case existing.HeadCommit != r.Base:
		return nil, fmt.Errorf("recovery required: branch %s moved", r.Branch)
	}
	return s.indexStore.FinishWorktree(ctx, r, agent)
}
