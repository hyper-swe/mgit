package git

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/storer"
	"github.com/go-git/go-git/v5/storage"
	"github.com/go-git/go-git/v5/storage/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A store can accept the files and folders of a change and then refuse the
// commit, or accept the commit and refuse the reference that would publish it.
// These tests refuse exactly one step and require the refusal to be reported
// and every reference to stay where it was. Refs: MGIT-9.2, FR-12, NFR-5

var errRefused = errors.New("injected: the store refused")

// refusingStorer refuses one kind of save, one reference or removals, and
// passes everything else to the real store.
type refusingStorer struct {
	storage.Storer
	save   plumbing.ObjectType // zero (InvalidObject) refuses no save
	ref    plumbing.ReferenceName
	remove bool
}

func (s *refusingStorer) SetEncodedObject(o plumbing.EncodedObject) (plumbing.Hash, error) {
	if s.save != plumbing.InvalidObject && o.Type() == s.save {
		return plumbing.ZeroHash, errRefused
	}
	return s.Storer.SetEncodedObject(o)
}

func (s *refusingStorer) SetReference(r *plumbing.Reference) error {
	if r.Name() == s.ref {
		return errRefused
	}
	return s.Storer.SetReference(r)
}

func (s *refusingStorer) CheckAndSetReference(next, old *plumbing.Reference) error {
	if next.Name() == s.ref {
		return errRefused
	}
	return s.Storer.CheckAndSetReference(next, old)
}

func (s *refusingStorer) RemoveReference(n plumbing.ReferenceName) error {
	if s.remove {
		return errRefused
	}
	return s.Storer.RemoveReference(n)
}

// refusalFixture is a repository with a main branch and a side branch that has
// one commit of its own, and a snapshot to list or prune.
type refusalFixture struct {
	repo       *Repository
	main, side string
}

func newRefusalFixture(t *testing.T) refusalFixture {
	t.Helper()
	repo := initTestRepo(t)
	ctx := context.Background()
	branches := NewBranchStore(repo)
	main := writeAndCommit(t, repo, "MGIT-1", map[string]string{"dir/a.txt": "a\n"})
	require.NoError(t, branches.CreateBranch(ctx, branchModel("side", main)))
	require.NoError(t, branches.SwitchBranch(ctx, "side"))
	side := writeAndCommit(t, repo, "MGIT-2", map[string]string{"dir/b.txt": "b\n"})
	require.NoError(t, branches.SwitchBranch(ctx, "main"))
	require.NoError(t, NewWorktreeStore(repo).Checkout(ctx, "main"))
	_, err := NewSnapshotStore(repo).Capture(ctx, "MGIT-1", fixedClock()())
	require.NoError(t, err)
	return refusalFixture{repo: repo, main: main, side: side}
}

// allRefs reads every reference, HEAD included.
func allRefs(t *testing.T, st storage.Storer) map[string]string {
	t.Helper()
	iter, err := st.IterReferences()
	require.NoError(t, err)
	refs := map[string]string{}
	require.NoError(t, iter.ForEach(func(r *plumbing.Reference) error {
		refs[r.Name().String()] = r.String()
		return nil
	}))
	return refs
}

func squashSide(t *testing.T, f refusalFixture) error {
	t.Helper()
	c := makeTestModelCommit(t, "MGIT-2")
	c.FileDiffs = nil
	_, err := NewCommitStore(f.repo).CreateSquashCommit(context.Background(), SquashCommitParams{
		Commit: c, TaskCommits: []string{f.side}, Branch: "squashed",
	})
	return err
}

func detachedCommit(t *testing.T, f refusalFixture) error {
	t.Helper()
	_, err := NewCommitStore(f.repo).CreateDetachedCommit(makeTestModelCommit(t, "MGIT-1"), f.main,
		[]SnapshotFile{{Path: "dir/new.txt", Content: []byte("new\n"), Mode: filemode.Regular}})
	return err
}

func capture(_ *testing.T, f refusalFixture) error {
	_, err := NewSnapshotStore(f.repo).Capture(context.Background(), "MGIT-1", fixedClock()().Add(time.Hour))
	return err
}

func TestRefusedSave_IsReportedAndNoReferenceMoves(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		refuse plumbing.ObjectType
		run    func(*testing.T, refusalFixture) error
	}{
		{"commit/commit", plumbing.CommitObject, func(t *testing.T, f refusalFixture) error {
			stageOneFile(t, f.repo, "c.txt", "c\n")
			c := makeTestModelCommit(t, "MGIT-1")
			c.FileDiffs = nil
			_, err := NewCommitStore(f.repo).CreateCommit(ctx, c)
			return err
		}},
		{"squash/tree", plumbing.TreeObject, squashSide},
		{"squash/commit", plumbing.CommitObject, squashSide},
		{"merge/commit", plumbing.CommitObject, func(_ *testing.T, f refusalFixture) error {
			_, err := NewMergeStore(f.repo).CreateMergeCommit(ctx, "merge side", f.side)
			return err
		}},
		{"detached/file", plumbing.BlobObject, detachedCommit},
		{"detached/folder", plumbing.TreeObject, detachedCommit},
		{"detached/commit", plumbing.CommitObject, detachedCommit},
		{"build tree/folder", plumbing.TreeObject, func(_ *testing.T, f refusalFixture) error {
			_, err := NewTreeStore(f.repo).BuildTree(ctx, nil)
			return err
		}},
		{"resync tree/folder", plumbing.TreeObject, func(_ *testing.T, f refusalFixture) error {
			_, err := NewCommitStore(f.repo).buildResyncTree()
			return err
		}},
		{"snapshot/file", plumbing.BlobObject, capture},
		{"snapshot/folder", plumbing.TreeObject, capture},
		{"snapshot/commit", plumbing.CommitObject, capture},
		{"first commit/commit", plumbing.CommitObject, func(_ *testing.T, f refusalFixture) error {
			return f.repo.createInitialCommit()
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRefusalFixture(t)
			before := allRefs(t, f.repo.repo.Storer)
			f.repo.repo.Storer = &refusingStorer{Storer: f.repo.repo.Storer, save: tc.refuse}

			require.ErrorIs(t, tc.run(t, f), errRefused)

			assert.Equal(t, before, allRefs(t, f.repo.repo.Storer))
		})
	}
}

func TestRefusedReferenceChange_IsReportedAndNoReferenceMoves(t *testing.T) {
	ctx := context.Background()
	mainRef := plumbing.NewBranchReferenceName("main")
	branchRef := plumbing.NewBranchReferenceName
	cases := []struct {
		name   string
		refuse refusingStorer
		run    func(*testing.T, refusalFixture) error
	}{
		{"create branch", refusingStorer{ref: branchRef("new")}, func(_ *testing.T, f refusalFixture) error {
			return NewBranchStore(f.repo).CreateBranch(ctx, branchModel("new", f.main))
		}},
		{"switch branch", refusingStorer{ref: plumbing.HEAD}, func(_ *testing.T, f refusalFixture) error {
			return NewBranchStore(f.repo).SwitchBranch(ctx, "side")
		}},
		{"fast-forward", refusingStorer{ref: mainRef}, func(_ *testing.T, f refusalFixture) error {
			return NewMergeStore(f.repo).FastForward(ctx, "main", f.side)
		}},
		{"merge commit", refusingStorer{ref: mainRef}, func(_ *testing.T, f refusalFixture) error {
			_, err := NewMergeStore(f.repo).CreateMergeCommit(ctx, "merge side", f.side)
			return err
		}},
		{"squash branch", refusingStorer{ref: branchRef("squashed")}, squashSide},
		{"checkout", refusingStorer{ref: plumbing.HEAD}, func(_ *testing.T, f refusalFixture) error {
			return NewWorktreeStore(f.repo).Checkout(ctx, "side")
		}},
		{"first main branch", refusingStorer{ref: mainRef}, func(_ *testing.T, f refusalFixture) error {
			return f.repo.createInitialCommit()
		}},
		{"prune a snapshot", refusingStorer{remove: true}, func(_ *testing.T, f refusalFixture) error {
			dropped, err := NewSnapshotStore(f.repo).Prune(ctx, "MGIT-1", 0)
			if dropped != 0 {
				return fmt.Errorf("reported %d snapshots dropped: %w", dropped, err)
			}
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRefusalFixture(t)
			before := allRefs(t, f.repo.repo.Storer)
			refuse := tc.refuse
			refuse.Storer = f.repo.repo.Storer
			f.repo.repo.Storer = &refuse

			err := tc.run(t, f)
			require.ErrorIs(t, err, errRefused)
			assert.NotContains(t, err.Error(), "snapshots dropped")

			assert.Equal(t, before, allRefs(t, f.repo.repo.Storer))
		})
	}
}

// TestFirstCommit_RefusedHEADIsReported: HEAD is the last step of the first
// commit, so main is already in place when it is refused. Refs: MGIT-9.2
func TestFirstCommit_RefusedHEADIsReported(t *testing.T) {
	f := newRefusalFixture(t)
	f.repo.repo.Storer = &refusingStorer{Storer: f.repo.repo.Storer, ref: plumbing.HEAD}

	err := f.repo.createInitialCommit()

	require.ErrorIs(t, err, errRefused)
	require.ErrorContains(t, err, "set HEAD to main")
}

// TestSyncingStorer_ReportsARefusedReference: the durability wrapper passes a
// refusal on and does not go on to report a synced write. Refs: NFR-3.3a
func TestSyncingStorer_ReportsARefusedReference(t *testing.T) {
	name := plumbing.NewBranchReferenceName("main")
	inner := &refusingStorer{Storer: memory.NewStorage(), ref: name}

	err := NewSyncingStorer(inner, t.TempDir()).SetReference(plumbing.NewHashReference(name, plumbing.ZeroHash))

	require.ErrorIs(t, err, errRefused)
}

// brokenWriteStorer hands out objects whose writer fails at one stage.
type brokenWriteStorer struct {
	storage.Storer
	stage string
}

func (s brokenWriteStorer) NewEncodedObject() plumbing.EncodedObject {
	return &brokenObject{stage: s.stage}
}

type brokenObject struct {
	plumbing.MemoryObject
	stage string
}

func (o *brokenObject) Writer() (io.WriteCloser, error) {
	if o.stage == "open" {
		return nil, errRefused
	}
	return brokenWriter{stage: o.stage}, nil
}

type brokenWriter struct{ stage string }

func (w brokenWriter) Write(p []byte) (int, error) {
	if w.stage == "write" {
		return 0, errRefused
	}
	return len(p), nil
}

func (w brokenWriter) Close() error {
	if w.stage == "close" {
		return errRefused
	}
	return nil
}

func TestWriteBlob_ReportsWhichStepFailed(t *testing.T) {
	for stage, want := range map[string]string{
		"open": "blob writer", "write": "write blob", "close": "close blob writer",
	} {
		t.Run(stage, func(t *testing.T) {
			st := brokenWriteStorer{Storer: memory.NewStorage(), stage: stage}

			hash, err := writeBlob(st, []byte("content"))

			require.ErrorIs(t, err, errRefused)
			require.ErrorContains(t, err, want+":")
			assert.True(t, hash.IsZero())
		})
	}
}

// TestUnreadableHistory_IsReportedNotTreatedAsEmpty: a commit or file content
// that cannot be read is an error, never an empty set of changes.
// Refs: MGIT-9.2, FR-12
func TestUnreadableHistory_IsReportedNotTreatedAsEmpty(t *testing.T) {
	ctx := context.Background()
	missing := plumbing.NewHash("1111111111111111111111111111111111111111")
	f := newRefusalFixture(t)
	setBranch(t, f.repo, "broken", missing)
	before := allRefs(t, f.repo.repo.Storer)
	merges := NewMergeStore(f.repo)

	_, err := merges.blobBytes(missing)
	require.ErrorIs(t, err, plumbing.ErrObjectNotFound)

	delta, err := merges.netDelta(missing.String(), f.side)
	require.Error(t, err)
	assert.Nil(t, delta)

	require.ErrorContains(t, NewWorktreeStore(f.repo).Checkout(ctx, "broken"), "load commit "+missing.String())
	assert.Equal(t, before, allRefs(t, f.repo.repo.Storer))

	_, err = NewBranchStore(f.repo).ListBranches(ctx)
	require.NoError(t, err, "the fixture lists branches while the store is healthy")
}

// listingStorer cannot list references.
type listingStorer struct{ storage.Storer }

func (listingStorer) IterReferences() (storer.ReferenceIter, error) { return nil, errRefused }

func TestUnlistableReferences_AreReportedNotTreatedAsNone(t *testing.T) {
	ctx := context.Background()
	f := newRefusalFixture(t)
	f.repo.repo.Storer = listingStorer{f.repo.repo.Storer}

	branches, err := NewBranchStore(f.repo).ListBranches(ctx)
	require.ErrorIs(t, err, errRefused)
	assert.Nil(t, branches)

	snapshots, err := NewSnapshotStore(f.repo).List(ctx, "MGIT-1")
	require.ErrorIs(t, err, errRefused)
	assert.Nil(t, snapshots)

	dropped, err := NewSnapshotStore(f.repo).Prune(ctx, "MGIT-1", 0)
	require.ErrorIs(t, err, errRefused)
	assert.Zero(t, dropped)
}
