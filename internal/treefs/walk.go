package treefs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
)

// Entry is one entry found by Walk. It is valid during the visit only.
type Entry struct {
	// Path is its path in the tree, with slashes.
	Path string
	// Info describes the entry itself; a link is not followed.
	Info fs.FileInfo

	dir *os.Root
}

// Open opens the entry for reading. It must be a regular file and still the one
// Info describes; anything else is refused without waiting for it.
func (e Entry) Open() (*os.File, error) {
	if !e.Info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", e.Path)
	}
	return openSeen(e.dir, e.Info.Name(), os.O_RDONLY, e.Info)
}

// Again looks at the entry once more, after Open found it replaced.
func (e Entry) Again() (Entry, error) {
	info, err := e.dir.Lstat(e.Info.Name())
	if err != nil {
		return e, err
	}
	e.Info = info
	return e, nil
}

// Readlink returns the text of a link.
func (e Entry) Readlink() (string, error) { return e.dir.Readlink(e.Info.Name()) }

// maxDepth is how many folders may lie inside each other. Each one is held open
// while its content is visited. Landing has the same limit.
const maxDepth = 1024

// maxPath is the longest path in bytes that Walk visits.
const maxPath = 4096

// ErrTooDeep is returned for a tree beyond one of these limits.
var ErrTooDeep = fmt.Errorf("the tree is too deep: more than %d folders inside each other, or a path of more than %d bytes", maxDepth, maxPath)

func tooDeep(path string) error {
	top, _, _ := strings.Cut(path, "/")
	return fmt.Errorf("%w, below %q", ErrTooDeep, top)
}

// Walk visits every entry of the tree in the order of their names, a folder
// before what is in it. When visit returns fs.SkipDir for a folder, its content
// is left out. Only real folders of the tree are entered. An entry that is gone
// by the time it is looked at is left out. A tree beyond maxDepth or maxPath is
// refused with ErrTooDeep.
func (t *Tree) Walk(visit func(Entry) error) error { return walk(t.root, "", 0, visit) }

func walk(dir *os.Root, prefix string, depth int, visit func(Entry) error) error {
	names, err := list(dir)
	if err != nil {
		return err
	}
	slices.Sort(names)
	for _, name := range names {
		if len(prefix)+len(name) > maxPath {
			return tooDeep(prefix + name)
		}
		info, err := dir.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		err = visit(Entry{Path: prefix + name, Info: info, dir: dir})
		if errors.Is(err, fs.SkipDir) && info.IsDir() {
			continue
		}
		if err != nil {
			return err
		}
		if info.IsDir() {
			if err := walkFolder(dir, name, prefix, depth+1, info, visit); err != nil {
				return err
			}
		}
	}
	return nil
}

func walkFolder(dir *os.Root, name, prefix string, depth int, seen fs.FileInfo, visit func(Entry) error) error {
	if depth > maxDepth {
		return tooDeep(prefix + name)
	}
	sub, err := enterSeen(dir, name, seen)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return parentError(err, prefix+name)
	}
	defer func() { _ = sub.Close() }()
	return walk(sub, prefix+name+"/", depth, visit)
}
