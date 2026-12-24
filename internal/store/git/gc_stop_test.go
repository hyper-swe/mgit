package git

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/osfs"
	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/revlist"
	"github.com/go-git/go-git/v5/storage/filesystem"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errDisk = errors.New("the disk does not answer")

// faults lets a file system fail at one change, counted from 1.
type faults struct {
	at      int  // the change that fails
	forGood bool // every later change fails too, as if the program had ended
	count   int
	names   []string
}

func (f *faults) change(name string) error {
	f.count++
	f.names = append(f.names, name)
	if f.at > 0 && (f.count == f.at || f.forGood && f.count > f.at) {
		return errDisk
	}
	return nil
}

// faultFS counts what changes the disk, and fails where faults says so.
type faultFS struct {
	billy.Filesystem
	faults *faults
}

type faultFile struct {
	billy.File
	faults *faults
}

func (f faultFile) Write(p []byte) (int, error) {
	if err := f.faults.change("write " + filepath.Base(f.Name())); err != nil {
		return 0, err
	}
	return f.File.Write(p)
}

func (f faultFS) file(name string, open func() (billy.File, error)) (billy.File, error) {
	if err := f.faults.change("create " + name); err != nil {
		return nil, err
	}
	file, err := open()
	if err != nil {
		return nil, err
	}
	return faultFile{file, f.faults}, nil
}

func (f faultFS) Create(name string) (billy.File, error) {
	return f.file(name, func() (billy.File, error) { return f.Filesystem.Create(name) })
}

func (f faultFS) TempFile(dir, prefix string) (billy.File, error) {
	return f.file(prefix, func() (billy.File, error) { return f.Filesystem.TempFile(dir, prefix) })
}

func (f faultFS) OpenFile(name string, flag int, perm os.FileMode) (billy.File, error) {
	open := func() (billy.File, error) { return f.Filesystem.OpenFile(name, flag, perm) }
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC) == 0 {
		return open()
	}
	return f.file(name, open)
}

func (f faultFS) Rename(from, to string) error {
	if err := f.faults.change("rename " + to); err != nil {
		return err
	}
	return f.Filesystem.Rename(from, to)
}

func (f faultFS) Remove(name string) error {
	if err := f.faults.change("remove " + name); err != nil {
		return err
	}
	return f.Filesystem.Remove(name)
}

func (f faultFS) MkdirAll(name string, perm os.FileMode) error {
	if err := f.faults.change("mkdir " + name); err != nil {
		return err
	}
	return f.Filesystem.MkdirAll(name, perm)
}

func (f faultFS) Chroot(path string) (billy.Filesystem, error) {
	inner, err := f.Filesystem.Chroot(path)
	if err != nil {
		return nil, err
	}
	return faultFS{inner, f.faults}, nil
}

// gcStoreOn opens the store in dir through a file system with these faults.
func gcStoreOn(t *testing.T, dir string, f *faults) *GCStore {
	t.Helper()
	repo, err := Open(dir, fixedClock())
	require.NoError(t, err)
	fs := faultFS{osfs.New(repo.MgitDir()), f}
	repo.repo, err = gogit.Open(filesystem.NewStorage(fs, cache.NewObjectLRUDefault()), nil)
	require.NoError(t, err)
	f.count, f.names = 0, nil
	return NewGCStore(repo)
}

func plainStore(dir string) *filesystem.Storage {
	return filesystem.NewStorage(osfs.New(filepath.Join(dir, mgitDirName)), cache.NewObjectLRUDefault())
}

// packedAndLoose makes a store with one pack and with loose objects, all of
// them reached from a branch, and names every object in it.
func packedAndLoose(t *testing.T) (string, []plumbing.Hash) {
	t.Helper()
	repo := initTestRepo(t)
	createCommitWithFile(t, repo, "one.txt", "one\n", "MGIT-1.1")
	require.NoError(t, NewGCStore(repo).PackLooseObjects(context.Background(), true))
	createCommitWithFile(t, repo, "two.txt", "two\n", "MGIT-1.1")
	head, err := repo.currentRef()
	require.NoError(t, err)
	all, err := revlist.Objects(plainStore(repo.Root()), []plumbing.Hash{head.Hash()}, nil)
	require.NoError(t, err)
	require.Greater(t, len(all), 6)
	return repo.Root(), all
}

func copyStore(t *testing.T, from string) string {
	t.Helper()
	to := t.TempDir()
	require.NoError(t, os.CopyFS(filepath.Join(to, mgitDirName), os.DirFS(filepath.Join(from, mgitDirName))))
	return to
}

// unreadable opens the store anew and names each object that it does not give
// with the content its id stands for.
func unreadable(dir string, want []plumbing.Hash) []string {
	var bad []string
	st := plainStore(dir)
	for _, h := range want {
		if err := readObject(st, h); err != nil {
			bad = append(bad, h.String()+": "+err.Error())
		}
	}
	return bad
}

func readObject(st *filesystem.Storage, h plumbing.Hash) error {
	obj, err := st.EncodedObject(plumbing.AnyObject, h)
	if err != nil {
		return err
	}
	r, err := obj.Reader()
	if err != nil {
		return err
	}
	content, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if plumbing.ComputeHash(obj.Type(), content) != h {
		return errors.New("other content")
	}
	return nil
}

// Whatever change to the disk is the last one, or fails, every object is still
// there afterwards, and the next gc works. Refs: FR-13.2
func TestGCStore_PackLooseObjects_StoppedAnywhere_LosesNothing(t *testing.T) {
	from, all := packedAndLoose(t)
	for name, forGood := range map[string]bool{"the_program_ends": true, "one_change_fails": false} {
		t.Run(name, func(t *testing.T) {
			var lost []string
			at := 1
			for ; ; at++ {
				dir := copyStore(t, from)
				f := &faults{at: at, forGood: forGood}
				err := gcStoreOn(t, dir, f).PackLooseObjects(context.Background(), true)
				if f.count < at {
					require.NoError(t, err)
					break
				}
				if bad := unreadable(dir, all); len(bad) > 0 {
					lost = append(lost, f.names[at-1])
					continue
				}
				next := gcStoreOn(t, dir, &faults{})
				if err := next.PackLooseObjects(context.Background(), true); err != nil {
					lost = append(lost, "the next gc fails after: "+f.names[at-1]+": "+err.Error())
				}
				assert.Empty(t, unreadable(dir, all), "after the next gc")
			}
			require.Greater(t, at, 10, "the faults were not reached")
			assert.Empty(t, lost, "%d of %d places lose objects", len(lost), at-1)
		})
	}
}

// An object file that holds other content than its id says is not packed, and
// nothing is deleted: the file is what shows the damage. Refs: FR-13.2
func TestGCStore_PackLooseObjects_DamagedObject_DeletesNothing(t *testing.T) {
	repo := initTestRepo(t)
	createCommitWithFile(t, repo, "one.txt", "one\n", "MGIT-1.1")
	createCommitWithFile(t, repo, "two.txt", "two\n", "MGIT-1.1")
	objects := filepath.Join(repo.MgitDir(), "objects")
	file := func(content string) string {
		id := plumbing.ComputeHash(plumbing.BlobObject, []byte(content)).String()
		return filepath.Join(objects, id[:2], id[2:])
	}
	other, err := os.ReadFile(file("two\n"))
	require.NoError(t, err)
	require.NoError(t, os.Remove(file("one\n")))
	require.NoError(t, os.WriteFile(file("one\n"), other, 0o600)) //nolint:gosec // a path the test builds under its own repository
	before := filesBelow(t, objects)

	err = NewGCStore(repo).PackLooseObjects(context.Background(), true)

	assert.ErrorContains(t, err, plumbing.ComputeHash(plumbing.BlobObject, []byte("one\n")).String())
	assert.Equal(t, before, filesBelow(t, objects))
}

func filesBelow(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	require.NoError(t, filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, strings.TrimPrefix(path, dir))
		}
		return err
	}))
	return files
}
