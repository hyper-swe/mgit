package treefs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ErrOutside is returned when a link on a path leads out of the tree.
var ErrOutside = errors.New("a link on this path leads out of the tree")

// maxLinks is how many links Follow takes on one path before it gives up.
const maxLinks = 40

// Follow returns the path that rel leads to when links are followed, as long as
// they stay in the tree. An entry that is missing is returned as it is named.
// An absolute link stays in the tree when its text starts with the tree's own
// path; a relative one may not climb above the tree, not even to come back.
//
// The answer is only a path: use it with the other methods, which follow no
// link, so a link put on it later is refused or replaced and never written
// through.
func (t *Tree) Follow(rel string) (string, error) {
	clean, err := Clean(rel)
	if err != nil {
		return "", err
	}
	todo, at, links := strings.Split(clean, "/"), []string{}, 0
	outside := ErrOutside
	for len(todo) > 0 {
		part := todo[0]
		todo = todo[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if len(at) == 0 {
				return "", outside
			}
			at = at[:len(at)-1]
			continue
		}
		at = append(at, part)
		here := strings.Join(at, "/")
		target, isLink, err := t.readlink(here)
		if err != nil {
			return "", err
		}
		if !isLink {
			continue
		}
		if links++; links > maxLinks {
			return "", fmt.Errorf("more than %d links on one path", maxLinks)
		}
		outside = fmt.Errorf("%w: %s", ErrOutside, here)
		at = at[:len(at)-1]
		if filepath.IsAbs(target) {
			inside, ok := t.inside(target)
			if !ok {
				return "", outside
			}
			target, at = inside, nil
		}
		todo = append(strings.Split(filepath.ToSlash(target), "/"), todo...)
	}
	if len(at) == 0 {
		return "", fmt.Errorf("%w: %q", ErrPath, rel)
	}
	return strings.Join(at, "/"), nil
}

// readlink returns the text of the link at rel. A missing entry is no link.
func (t *Tree) readlink(rel string) (target string, isLink bool, err error) {
	err = t.at(rel, false, func(dir *os.Root, name string) error {
		info, err := dir.Lstat(name)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			return err
		}
		isLink = true
		target, err = dir.Readlink(name)
		return err
	})
	return target, isLink, ignoreMissing(err)
}

// inside returns the absolute path target as a path in the tree. The tree's own
// path counts as it was given to Open and with its links resolved.
func (t *Tree) inside(target string) (string, bool) {
	base, err := filepath.Abs(t.root.Name())
	if err != nil {
		return "", false
	}
	bases := []string{base}
	if real, err := filepath.EvalSymlinks(base); err == nil {
		bases = append(bases, real)
	}
	for _, base := range bases {
		if rel, err := filepath.Rel(base, target); err == nil && filepath.IsLocal(rel) {
			return rel, true
		}
	}
	return "", false
}

// ReadFile returns what the regular file at rel holds. Any other kind of entry
// is refused without waiting for it.
func (t *Tree) ReadFile(rel string) ([]byte, error) {
	var data []byte
	err := t.at(rel, false, func(dir *os.Root, name string) error {
		info, err := dir.Lstat(name)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", rel)
		}
		f, err := openSeen(dir, name, os.O_RDONLY, info)
		if err != nil {
			return err
		}
		data, err = io.ReadAll(f)
		return errors.Join(err, f.Close())
	})
	return data, err
}
