// Package treefs reads, writes and removes entries of a directory tree by
// their path in that tree, using only real folders of the tree on the way.
//
// Every folder on a path is opened from the one above it and compared with
// what was seen there, so a path whose folder is a link, or anything else that
// is not a folder, is refused with a ParentError. os.Root alone does not give
// this: it keeps a path inside the tree but still follows a link that stays
// inside.
package treefs

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

var (
	// ErrPath is returned for a path that does not name an entry in the tree.
	ErrPath = errors.New("path does not name an entry in the tree")
	// ErrParent is returned when a folder on the way is not a real folder.
	ErrParent = errors.New("a folder on this path is not a folder of the tree")
	// ErrChanged is returned when an entry was replaced while it was opened.
	ErrChanged = errors.New("the entry was replaced while it was opened")
)

// ParentError names the folder that made a path unusable.
type ParentError struct {
	// Folder is its path in the tree.
	Folder string
}

func (e *ParentError) Error() string { return fmt.Sprintf("%v: %s", ErrParent, e.Folder) }

func (e *ParentError) Unwrap() error { return ErrParent }

// Tree is an open directory tree. Close it after use.
type Tree struct{ root *os.Root }

// Open opens the tree at dir. The caller chooses dir, so links in dir itself
// are followed; the rule of this package starts below it.
func Open(dir string) (*Tree, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Tree{root: root}, nil
}

// Close releases the tree.
func (t *Tree) Close() error { return t.root.Close() }

// Clean returns rel in its shortest form with slashes, or ErrPath when it is
// absolute, climbs out, or names the top of the tree.
func Clean(rel string) (string, error) {
	clean := path.Clean(filepath.ToSlash(rel))
	if rel == "" || clean == "." || !filepath.IsLocal(filepath.FromSlash(clean)) || strings.HasPrefix(clean, "/") {
		return "", fmt.Errorf("%w: %q", ErrPath, rel)
	}
	return clean, nil
}

// Lstat describes the entry at rel itself; a link is not followed.
func (t *Tree) Lstat(rel string) (fs.FileInfo, error) {
	var info fs.FileInfo
	err := t.at(rel, false, func(dir *os.Root, name string) (err error) {
		info, err = dir.Lstat(name)
		return err
	})
	return info, err
}

// ReadDir returns the names in the folder at rel.
func (t *Tree) ReadDir(rel string) ([]string, error) {
	var names []string
	err := t.at(rel, false, func(dir *os.Root, name string) error {
		sub, err := enter(dir, name)
		if err != nil {
			return parentError(err, rel)
		}
		defer func() { _ = sub.Close() }()
		names, err = list(sub)
		return err
	})
	return names, err
}

// Spelling returns the path of the entry that the disk opens for rel when its
// name is spelled in another way there, and "" when it is spelled like rel or is
// missing. folder reports whether that entry is a folder.
func (t *Tree) Spelling(rel string) (found string, folder bool, err error) {
	err = t.at(rel, false, func(dir *os.Root, name string) error {
		info, err := dir.Lstat(name)
		if err != nil {
			return err
		}
		folder = info.IsDir()
		names, err := list(dir)
		if err != nil || slices.Contains(names, name) {
			return err
		}
		for _, other := range names {
			if now, err := dir.Lstat(other); err == nil && os.SameFile(info, now) {
				found = path.Join(path.Dir(filepath.ToSlash(rel)), other)
			}
		}
		if found == "" {
			return ErrChanged
		}
		return nil
	})
	if errors.Is(err, ErrParent) {
		return "", false, nil // nothing of that name can be there
	}
	return found, folder, ignoreMissing(err)
}

// HoldsOnly reports whether every entry below the folder rel, at any depth, is
// a folder or is accepted by ok, which gets paths in the tree.
func (t *Tree) HoldsOnly(rel string, ok func(path string) bool) (bool, error) {
	names, err := t.ReadDir(rel)
	if err != nil {
		return false, err
	}
	for _, name := range names {
		child := rel + "/" + name
		if ok(child) {
			continue
		}
		info, err := t.Lstat(child)
		if err != nil || !info.IsDir() {
			return false, err
		}
		if only, err := t.HoldsOnly(child, ok); err != nil || !only {
			return false, err
		}
	}
	return true, nil
}

// WriteFile makes rel a regular file holding what r reads, with mode perm. It
// makes missing folders. A regular file already there is rewritten in place
// and keeps its inode; any other entry is removed first, which fails for a
// folder that holds more than empty folders.
func (t *Tree) WriteFile(rel string, r io.Reader, perm fs.FileMode) error {
	return t.put(rel, r, perm, openForWrite)
}

// ReplaceFile makes rel a new regular file holding what r reads, with mode
// perm. What was there is removed first, so another name of an old file keeps
// the old content. A folder must hold nothing but empty folders.
func (t *Tree) ReplaceFile(rel string, r io.Reader, perm fs.FileMode) error {
	return t.put(rel, r, perm, func(dir *os.Root, name string, perm fs.FileMode) (*os.File, error) {
		if err := clearEntry(dir, name); err != nil {
			return nil, err
		}
		return createFile(dir, name, perm)
	})
}

// UpdateFile is WriteFile, but a regular file already there keeps its mode.
func (t *Tree) UpdateFile(rel string, r io.Reader, perm fs.FileMode) error {
	info, err := t.Lstat(rel)
	if err == nil && info.Mode().IsRegular() {
		perm = info.Mode().Perm()
	}
	if err := ignoreMissing(err); err != nil {
		return err
	}
	return t.WriteFile(rel, r, perm)
}

// CreateFile is WriteFile for a path where nothing is expected. An entry that
// is there after all is left as it is and the error is fs.ErrExist; only a
// folder that holds nothing but empty folders gives way.
func (t *Tree) CreateFile(rel string, r io.Reader, perm fs.FileMode) error {
	return t.put(rel, r, perm, createFile)
}

func (t *Tree) put(rel string, r io.Reader, perm fs.FileMode, open func(*os.Root, string, fs.FileMode) (*os.File, error)) error {
	return t.at(rel, true, func(dir *os.Root, name string) error {
		f, err := open(dir, name, perm)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, r)
		// The mode given at creation passes the umask and does not apply to a
		// file that was already there. A file that has the mode is left alone:
		// it may be another user's, which this one may write but not chmod.
		if info, e := f.Stat(); err == nil && (e != nil || info.Mode() != perm) {
			err = f.Chmod(perm)
		}
		return errors.Join(err, f.Close())
	})
}

// WriteLink makes rel a link with the text target. It makes missing folders
// and replaces what is there, except a folder that holds more than empty
// folders.
func (t *Tree) WriteLink(rel, target string) error {
	return t.at(rel, true, func(dir *os.Root, name string) error {
		if err := clearEntry(dir, name); err != nil {
			return err
		}
		return dir.Symlink(target, name)
	})
}

// CreateLink is WriteLink for a path where nothing is expected, with the rule
// of CreateFile.
func (t *Tree) CreateLink(rel, target string) error {
	return t.at(rel, true, func(dir *os.Root, name string) error {
		if err := clearFolder(dir, name); err != nil {
			return err
		}
		return dir.Symlink(target, name)
	})
}

// Remove removes the entry at rel. An entry that is already gone is not an
// error; a folder that is not empty is.
func (t *Tree) Remove(rel string) error {
	return ignoreMissing(t.at(rel, false, func(dir *os.Root, name string) error {
		return dir.Remove(name)
	}))
}

// RemoveFolder removes the folder at rel, which must hold nothing but empty
// folders. It leaves any other kind of entry alone.
func (t *Tree) RemoveFolder(rel string) error {
	return ignoreMissing(t.at(rel, false, clearFolder))
}

// Empty makes the regular file at rel zero bytes long. It does nothing when
// rel is missing, is not a regular file, or is replaced meanwhile.
func (t *Tree) Empty(rel string) error {
	return ignoreMissing(t.at(rel, false, func(dir *os.Root, name string) error {
		info, err := dir.Lstat(name)
		if err != nil || !info.Mode().IsRegular() {
			return err
		}
		f, err := openSame(dir, name, info)
		if errors.Is(err, ErrChanged) {
			return nil
		}
		if err != nil {
			return err
		}
		return errors.Join(f.Truncate(0), f.Close())
	}))
}

func ignoreMissing(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// at runs do with the open folder that holds rel, and rel's own name.
func (t *Tree) at(rel string, create bool, do func(dir *os.Root, name string) error) error {
	clean, err := Clean(rel)
	if err != nil {
		return err
	}
	parts := strings.Split(clean, "/")
	dir := t.root
	defer func() {
		if dir != t.root {
			_ = dir.Close()
		}
	}()
	for i, part := range parts[:len(parts)-1] {
		if create {
			if err := dir.Mkdir(part, 0o750); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
		}
		next, err := enter(dir, part)
		if err != nil {
			return parentError(err, strings.Join(parts[:i+1], "/"))
		}
		if dir != t.root {
			_ = dir.Close()
		}
		dir = next
	}
	return do(dir, parts[len(parts)-1])
}

// parentError adds the folder's path to a refusal by enter.
func parentError(err error, folder string) error {
	if errors.Is(err, ErrParent) {
		return &ParentError{Folder: folder}
	}
	return err
}

// enter opens the folder name in dir. The folder that was opened must be the
// one Lstat saw under that name, so an entry put there in between is refused.
func enter(dir *os.Root, name string) (*os.Root, error) {
	seen, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	return enterSeen(dir, name, seen)
}

// enterSeen opens the folder that seen describes, and nothing else.
func enterSeen(dir *os.Root, name string, seen fs.FileInfo) (*os.Root, error) {
	if !seen.IsDir() {
		return nil, ErrParent
	}
	// The trailing "." makes the system open name as a folder or fail; without
	// it, opening a pipe put there in between could wait for ever.
	sub, err := dir.OpenRoot(name + string(filepath.Separator) + ".")
	if err != nil {
		if now, e := dir.Lstat(name); e == nil && !now.IsDir() {
			return nil, ErrParent
		}
		return nil, err
	}
	opened, err := sub.Stat(".")
	if err != nil {
		_ = sub.Close()
		return nil, err
	}
	if !os.SameFile(seen, opened) {
		_ = sub.Close()
		return nil, ErrParent
	}
	return sub, nil
}

// openForWrite returns name in dir as an empty regular file open for writing.
func openForWrite(dir *os.Root, name string, perm fs.FileMode) (*os.File, error) {
	info, err := dir.Lstat(name)
	if err == nil && info.Mode().IsRegular() {
		f, err := openSame(dir, name, info)
		if err != nil {
			return nil, err
		}
		if err := f.Truncate(0); err != nil {
			return nil, errors.Join(err, f.Close())
		}
		return f, nil
	}
	if err := clearEntry(dir, name); err != nil {
		return nil, err
	}
	return createFile(dir, name, perm)
}

// createFile makes the new regular file name. O_EXCL: an entry that is there
// is an error, never opened.
func createFile(dir *os.Root, name string, perm fs.FileMode) (*os.File, error) {
	if err := clearFolder(dir, name); err != nil {
		return nil, err
	}
	return dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
}

// clearEntry removes the entry name, if there is one. A folder must hold
// nothing but empty folders.
func clearEntry(dir *os.Root, name string) error {
	if err := clearFolder(dir, name); err != nil {
		return err
	}
	return ignoreMissing(dir.Remove(name))
}

// clearFolder removes name when it is a folder that holds nothing but empty
// folders, and fails for a folder with anything else in it. It leaves any other
// kind of entry alone.
func clearFolder(dir *os.Root, name string) error { return clearFolderAt(dir, name, 1) }

func clearFolderAt(dir *os.Root, name string, depth int) error {
	info, err := dir.Lstat(name)
	if err != nil || !info.IsDir() {
		return ignoreMissing(err)
	}
	if depth > maxDepth {
		return ErrTooDeep
	}
	sub, err := enterSeen(dir, name, info)
	if err != nil {
		return err
	}
	names, err := list(sub)
	for _, child := range names {
		if err == nil {
			err = clearFolderAt(sub, child, depth+1)
		}
	}
	if err := errors.Join(err, sub.Close()); err != nil {
		return err
	}
	// The system refuses this when something is left in the folder.
	return ignoreMissing(dir.Remove(name))
}

func list(dir *os.Root) ([]string, error) {
	f, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	names, err := f.Readdirnames(-1)
	return names, errors.Join(err, f.Close())
}

// openSame opens the existing regular file name for writing. Nothing is changed
// when it is not the file seen describes.
func openSame(dir *os.Root, name string, seen fs.FileInfo) (*os.File, error) {
	return openSeen(dir, name, os.O_WRONLY, seen)
}

// openSeen opens the regular file that seen describes, and nothing else.
func openSeen(dir *os.Root, name string, flag int, seen fs.FileInfo) (*os.File, error) {
	f, err := dir.OpenFile(name, flag|nonBlock, 0)
	if err != nil {
		if now, e := dir.Lstat(name); e == nil && !os.SameFile(seen, now) {
			return nil, ErrChanged
		}
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	if !os.SameFile(seen, opened) {
		return nil, errors.Join(ErrChanged, f.Close())
	}
	return f, nil
}
