package git

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/go-git/go-billy/v5/util"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/storer"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

// keptRefPrefix holds one ref for each line of recorded commits that no branch
// leads to any more. Packing keeps only what a ref reaches. Refs: FR-12
const keptRefPrefix = "refs/mgit-kept/"

// gcStageRef is where a new ref is written before it gets its name.
const gcStageRef = gcStageDir + "/kept-ref"

// KeptCommits says what KeepRecorded did.
type KeptCommits struct {
	// Refs is the number of refs written.
	Refs int
	// Incomplete names recorded commits that got no ref, because the store does
	// not hold all of their files or history, or because they hold a link or a
	// submodule. A ref to one would make every later pack fail.
	Incomplete []string
}

// KeepRecorded gives a ref to each commit in recorded, newest first, that no
// ref reaches, so that packing keeps it. A commit that is not in this store at
// all, as after a bundle import, is passed over. Refs: FR-12, FR-13.2
func (g *GCStore) KeepRecorded(_ context.Context, recorded []string) (KeptCommits, error) {
	var kept KeptCommits
	st := g.repo.repo.Storer
	reached, err := reachedCommits(st)
	if err != nil {
		return kept, err
	}
	check := wholeCheck{st: st, commits: make(map[plumbing.Hash]bool, len(reached)), trees: map[plumbing.Hash]bool{}}
	for h := range reached {
		check.commits[h] = true
	}
	for _, id := range recorded {
		h := plumbing.NewHash(id)
		if reached[h] {
			continue
		}
		if errors.Is(st.HasEncodedObject(h), plumbing.ErrObjectNotFound) {
			continue
		}
		if !check.commit(h) {
			kept.Incomplete = append(kept.Incomplete, id)
			continue
		}
		if err := g.writeKeptRef(h); err != nil {
			return kept, fmt.Errorf("keep recorded commit %s: %w", id, err)
		}
		kept.Refs++
		if err := walkCommits(st, h, reached); err != nil {
			return kept, err
		}
	}
	if kept.Refs == 0 {
		return kept, nil
	}
	// The folder of the refs may be new, so the one above it is synced too.
	for _, dir := range []string{keptRefPrefix, "refs"} {
		if err := g.sync(filepath.Join(g.storeDir(), dir)); err != nil {
			return kept, fmt.Errorf("sync the refs of recorded commits: %w", err)
		}
	}
	return kept, nil
}

// writeKeptRef gives the commit h its ref. go-git writes a ref in its place and
// syncs nothing, so a power loss can leave an empty file there, and then no list
// of refs can be read. This one is on the disk before it gets its name.
func (g *GCStore) writeKeptRef(h plumbing.Hash) error {
	st, ok := g.repo.repo.Storer.(*filesystem.Storage)
	if !ok {
		return fmt.Errorf("not a store on disk: %T", g.repo.repo.Storer)
	}
	fs := st.Filesystem()
	if err := util.WriteFile(fs, gcStageRef, []byte(h.String()+"\n"), 0o666); err != nil {
		return err
	}
	if err := g.sync(filepath.Join(g.storeDir(), gcStageRef)); err != nil {
		return err
	}
	return fs.Rename(gcStageRef, keptRefPrefix+h.String())
}

// PackKeepingOldPacks packs like PackLooseObjects. It deletes an old pack only
// when the new one holds all of its objects.
func (g *GCStore) PackKeepingOldPacks(_ context.Context) error {
	return g.repack(false)
}

// reachedCommits returns every commit that some ref leads to.
func reachedCommits(st storer.Storer) (map[plumbing.Hash]bool, error) {
	refs, err := st.IterReferences()
	if err != nil {
		return nil, fmt.Errorf("list refs: %w", err)
	}
	defer refs.Close()
	reached := map[plumbing.Hash]bool{}
	err = refs.ForEach(func(ref *plumbing.Reference) error {
		if ref.Type() != plumbing.HashReference {
			return nil
		}
		h, isCommit, err := commitOf(st, ref.Hash())
		if err != nil || !isCommit {
			return err
		}
		return walkCommits(st, h, reached)
	})
	if err != nil {
		return nil, fmt.Errorf("walk refs: %w", err)
	}
	return reached, nil
}

// commitOf follows tags from h to the commit that they name. A ref can also lead
// to something else; packing looks at that by itself.
func commitOf(st storer.EncodedObjectStorer, h plumbing.Hash) (plumbing.Hash, bool, error) {
	for {
		obj, err := st.EncodedObject(plumbing.AnyObject, h)
		if err != nil {
			return h, false, fmt.Errorf("read object %s: %w", h, err)
		}
		if obj.Type() != plumbing.TagObject {
			return h, obj.Type() == plumbing.CommitObject, nil
		}
		tag, err := object.DecodeTag(st, obj)
		if err != nil {
			return h, false, fmt.Errorf("read tag %s: %w", h, err)
		}
		h = tag.Target
	}
}

// walkCommits adds the commit at from and all its ancestors to seen.
func walkCommits(st storer.EncodedObjectStorer, from plumbing.Hash, seen map[plumbing.Hash]bool) error {
	next := []plumbing.Hash{from}
	for len(next) > 0 {
		h := next[len(next)-1]
		next = next[:len(next)-1]
		if seen[h] {
			continue
		}
		c, err := object.GetCommit(st, h)
		if err != nil {
			return fmt.Errorf("read commit %s: %w", h, err)
		}
		seen[h] = true
		next = append(next, c.ParentHashes...)
	}
	return nil
}

// wholeCheck answers whether packing could read a commit with all its history.
// What was answered once is remembered; the maps start with what is reached.
type wholeCheck struct {
	st      storer.EncodedObjectStorer
	commits map[plumbing.Hash]bool
	trees   map[plumbing.Hash]bool
}

func (w *wholeCheck) commit(h plumbing.Hash) bool {
	if whole, known := w.commits[h]; known {
		return whole
	}
	w.commits[h] = false
	c, err := object.GetCommit(w.st, h)
	if err != nil || !w.tree(c.TreeHash) {
		return false
	}
	for _, p := range c.ParentHashes {
		if !w.commit(p) {
			return false
		}
	}
	w.commits[h] = true
	return true
}

func (w *wholeCheck) tree(h plumbing.Hash) bool {
	if whole, known := w.trees[h]; known {
		return whole
	}
	w.trees[h] = false
	t, err := object.GetTree(w.st, h)
	if err != nil {
		return false
	}
	for _, e := range t.Entries {
		switch e.Mode {
		case filemode.Dir:
			if !w.tree(e.Hash) {
				return false
			}
		case filemode.Regular, filemode.Executable:
			if w.st.HasEncodedObject(e.Hash) != nil {
				return false
			}
		default:
			// go-git's packing stops with an error at a link or a submodule.
			return false
		}
	}
	w.trees[h] = true
	return true
}
