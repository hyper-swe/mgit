package git

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/util"
	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/format/idxfile"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

// gcStageDir is the folder under .mgit in which a new pack is made and checked.
// It only ever holds copies, so what a stopped gc left there can go.
const gcStageDir = "gc-new-pack"

// packPath is where a store keeps its packs, below its own folder.
var packPath = filepath.Join("objects", "pack")

// repack puts every object that a ref reaches into one new pack, and then
// deletes the loose objects that are in it and the old packs. Without
// deleteOldPacks an old pack goes only when the new one holds all of its objects.
//
// go-git deletes loose objects before the new pack has its index and its name,
// and syncs nothing. So go-git only makes the pack here, in a folder of its own.
// Nothing is deleted before the pack is synced, each object was read back from
// it, and it is in its place. A stop at any point loses nothing. Refs: FR-13.2
func (g *GCStore) repack(deleteOldPacks bool) error {
	st, ok := g.repo.repo.Storer.(*filesystem.Storage)
	if !ok {
		return fmt.Errorf("repack objects: not a store on disk: %T", g.repo.repo.Storer)
	}
	fs := st.Filesystem()
	if err := util.RemoveAll(fs, gcStageDir); err != nil {
		return fmt.Errorf("remove what an earlier gc left: %w", err)
	}
	defer func() { _ = util.RemoveAll(fs, gcStageDir) }() // the next gc tries again
	stageFS, err := fs.Chroot(gcStageDir)
	if err != nil {
		return fmt.Errorf("make the folder for the new pack: %w", err)
	}

	plan := &packPlan{Storage: st, stage: filesystem.NewStorage(stageFS, cache.NewObjectLRUDefault()), packed: map[plumbing.Hash]bool{}}
	repo, err := gogit.Open(plan, nil)
	if err != nil {
		return fmt.Errorf("repack objects: %w", err)
	}
	if err := repo.RepackObjects(&gogit.RepackConfig{}); err != nil {
		if damaged := g.damagedFile(plan.packed); damaged != nil {
			return damaged
		}
		return fmt.Errorf("repack objects: %w", err)
	}

	// Read from the disk again, not through what the writer still remembers.
	written := filesystem.NewStorage(stageFS, cache.NewObjectLRUDefault())
	packs, err := written.ObjectPacks()
	if err != nil {
		return fmt.Errorf("find the new pack: %w", err)
	}
	if len(packs) != 1 {
		return fmt.Errorf("repack objects: %d new packs instead of one", len(packs))
	}
	if err := g.publish(packs[0], written, plan.packed); err != nil {
		return err
	}
	st.Reindex()

	for _, h := range plan.loose {
		if err := st.DeleteLooseObject(h); err != nil {
			return fmt.Errorf("delete packed loose object %s: %w", h, err)
		}
	}
	for _, h := range plan.oldPacks {
		if !deleteOldPacks {
			replaced, err := allIn(fs, h, plan.packed)
			if err != nil {
				return fmt.Errorf("read the index of old pack %s: %w", h, err)
			}
			if !replaced {
				continue
			}
		}
		if err := st.DeleteOldObjectPackAndIndex(h, time.Time{}); err != nil {
			return fmt.Errorf("delete old pack %s: %w", h, err)
		}
	}
	return nil
}

// publish syncs the new pack, reads it back and moves it to the other packs.
func (g *GCStore) publish(pack plumbing.Hash, written *filesystem.Storage, packed map[plumbing.Hash]bool) error {
	fs := g.repo.repo.Storer.(*filesystem.Storage).Filesystem()
	stage := filepath.Join(gcStageDir, packPath)
	// The index goes first: a store looks for packs, and then for their index.
	names := []string{fmt.Sprintf("pack-%s.idx", pack), fmt.Sprintf("pack-%s.pack", pack)}
	for _, name := range names {
		if err := g.sync(filepath.Join(g.storeDir(), stage, name)); err != nil {
			return fmt.Errorf("sync the new pack: %w", err)
		}
	}
	for h := range packed {
		if err := readBack(written, h); err != nil {
			if damaged := g.damagedFile(map[plumbing.Hash]bool{h: true}); damaged != nil {
				return damaged
			}
			return fmt.Errorf("the new pack does not give object %s back, nothing was deleted: %w", h, err)
		}
	}
	for _, name := range names {
		to := filepath.Join(packPath, name)
		// The same objects give the same name. Windows does not replace a
		// read-only file.
		if err := os.Chmod(filepath.Join(g.storeDir(), to), 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("replace %s: %w", name, err)
		}
		if err := fs.Rename(filepath.Join(stage, name), to); err != nil {
			return fmt.Errorf("move the new pack into place: %w", err)
		}
	}
	// The folder pack may be new, so the one above it is synced too.
	for _, dir := range []string{packPath, filepath.Dir(packPath)} {
		if err := g.sync(filepath.Join(g.storeDir(), dir)); err != nil {
			return fmt.Errorf("sync the new pack: %w", err)
		}
	}
	return nil
}

// allIn says whether every object of the pack is one of these.
func allIn(fs billy.Filesystem, pack plumbing.Hash, objects map[plumbing.Hash]bool) (bool, error) {
	f, err := fs.Open(filepath.Join(packPath, fmt.Sprintf("pack-%s.idx", pack)))
	if err != nil {
		return false, err
	}
	defer f.Close() //nolint:errcheck // nothing was written
	idx := idxfile.NewMemoryIndex()
	if err := idxfile.NewDecoder(f).Decode(idx); err != nil {
		return false, err
	}
	entries, err := idx.Entries()
	if err != nil {
		return false, err
	}
	defer entries.Close() //nolint:errcheck // nothing was written
	for {
		e, err := entries.Next()
		if errors.Is(err, io.EOF) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		if !objects[e.Hash] {
			return false, nil
		}
	}
}

// damagedFile looks for a single object file that does not hold what its id
// says, and returns an error that says what to do about it. It returns nil when
// each of these objects that has such a file is in order.
func (g *GCStore) damagedFile(objects map[plumbing.Hash]bool) error {
	fs := g.repo.repo.Storer.(*filesystem.Storage).Filesystem()
	for h := range objects {
		name := filepath.Join("objects", h.String()[:2], h.String()[2:])
		if _, err := fs.Lstat(name); err != nil {
			continue // it is in a pack
		}
		// A store reads single files first until it has read its packs.
		damage := readBack(filesystem.NewStorage(fs, cache.NewObjectLRUDefault()), h)
		if damage == nil {
			continue
		}
		advice := "Put the file back from a copy of .mgit, if there is one"
		packs := filesystem.NewStorage(fs, cache.NewObjectLRUDefault())
		_ = packs.HasEncodedObject(plumbing.ZeroHash) // reads the packs' indexes; no object has this id
		if readBack(packs, h) == nil {
			advice = "An old pack holds a good copy: move that file out of .mgit and run gc again"
		}
		return fmt.Errorf("object %s is damaged, nothing was deleted. Its file is %s. %s: %w",
			h, filepath.Join(g.storeDir(), name), advice, damage)
	}
	return nil
}

// storeDir is the folder of the store. For a linked worktree that is the one of
// the project, not of the worktree.
func (g *GCStore) storeDir() string {
	return g.repo.repo.Storer.(*filesystem.Storage).Filesystem().Root()
}

// packPlan is a store that go-git can pack. It writes the new pack to stage and
// deletes nothing; it notes what was packed and what could be deleted then.
type packPlan struct {
	*filesystem.Storage
	stage *filesystem.Storage

	mu       sync.Mutex // go-git compares objects on several goroutines
	packed   map[plumbing.Hash]bool
	loose    []plumbing.Hash
	oldPacks []plumbing.Hash
}

func (p *packPlan) note(h plumbing.Hash) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.packed[h] = true
}

// PackfileWriter writes the new pack to the stage.
func (p *packPlan) PackfileWriter() (io.WriteCloser, error) { return p.stage.PackfileWriter() }

// EncodedObject notes the object; go-git reads each one it packs.
func (p *packPlan) EncodedObject(t plumbing.ObjectType, h plumbing.Hash) (plumbing.EncodedObject, error) {
	p.note(h)
	return p.Storage.EncodedObject(t, h)
}

// DeltaObject notes the object, as EncodedObject does.
func (p *packPlan) DeltaObject(t plumbing.ObjectType, h plumbing.Hash) (plumbing.EncodedObject, error) {
	p.note(h)
	return p.Storage.DeltaObject(t, h)
}

// DeleteLooseObject only notes that the object can go. It must be in the pack.
func (p *packPlan) DeleteLooseObject(h plumbing.Hash) error {
	p.note(h)
	p.loose = append(p.loose, h)
	return nil
}

// DeleteOldObjectPackAndIndex only notes that the pack can go.
func (p *packPlan) DeleteOldObjectPackAndIndex(h plumbing.Hash, _ time.Time) error {
	p.oldPacks = append(p.oldPacks, h)
	return nil
}

// readBack reads one object and checks its content against its id.
func readBack(st *filesystem.Storage, h plumbing.Hash) error {
	obj, err := st.EncodedObject(plumbing.AnyObject, h)
	if err != nil {
		return err
	}
	r, err := obj.Reader()
	if err != nil {
		return err
	}
	defer r.Close() //nolint:errcheck // nothing was written
	sum := plumbing.NewHasher(obj.Type(), obj.Size())
	if _, err := io.Copy(sum, r); err != nil {
		return err
	}
	if got := sum.Sum(); got != h {
		return fmt.Errorf("its content has the id %s", got)
	}
	return nil
}

// syncPath makes a file or the names in a folder safe against a power loss.
func syncPath(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		if runtime.GOOS == "windows" {
			return nil // Windows cannot sync a folder
		}
		return syncDir(path)
	}
	// A pack is read-only, and Windows syncs only what is open for writing.
	mode := info.Mode().Perm()
	if mode&0o200 == 0 {
		if err := os.Chmod(path, 0o600); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // a path inside the store
	if err != nil {
		return err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Chmod(path, mode)
}
