package guestbase

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// A base is filled from an image, which may hold links that point anywhere.
// A link on the way to a path is followed as a container runtime
// follows it: an absolute target starts at the top of the base. A target that
// climbs above the base is refused, and everything written or removed goes
// through an os.Root on the base as a second guard. Refs: HSWE-47.17

// maxLinks bounds the links one path may pass through, so a loop ends.
const maxLinks = 40

// resolveDir is where the folder rel is in the base, with every link on the
// way followed. The result holds no link; parts of it may not exist yet.
func resolveDir(root *os.Root, rel string) (string, error) {
	pending := strings.Split(filepath.ToSlash(rel), "/")
	var found []string
	links := 0
	for len(pending) > 0 {
		part := pending[0]
		pending = pending[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if len(found) == 0 {
				return "", fmt.Errorf("guest base: a link on the way to %q escapes the base directory", rel)
			}
			found = found[:len(found)-1]
			continue
		}
		next := filepath.Join(append(append([]string(nil), found...), part)...)
		info, err := root.Lstat(next)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if err != nil || info.Mode()&fs.ModeSymlink == 0 {
			found = append(found, part)
			continue
		}
		if links++; links > maxLinks {
			return "", fmt.Errorf("guest base: too many links on the way to %q", rel)
		}
		target, err := root.Readlink(next)
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(target, "/") {
			found = nil
		}
		pending = append(strings.Split(target, "/"), pending...)
	}
	if len(found) == 0 {
		return ".", nil
	}
	return filepath.Join(found...), nil
}

// resolveEntry is where rel itself is: the folder holding it is resolved, and
// its own name is kept, so a link there is replaced and never followed.
func resolveEntry(root *os.Root, rel string) (string, error) {
	if rel == "." {
		return rel, nil
	}
	dir, err := resolveDir(root, filepath.Dir(rel))
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, filepath.Base(rel)), nil
}

// entryPath is the path, relative to the base, that an image entry names. A
// leading slash means the top of the base, as it does to a container runtime.
func entryPath(name string) (string, error) {
	sep := string(os.PathSeparator)
	rel := filepath.Clean(strings.TrimLeft(filepath.FromSlash(name), sep))
	if rel == ".." || strings.HasPrefix(rel, ".."+sep) {
		return "", fmt.Errorf(
			"guest base: layer entry %q escapes the base directory; refusing to extract", name)
	}
	return rel, nil
}

// makeDir makes the folder rel. A link already there is left as it is.
func makeDir(root *os.Root, rel string, perm fs.FileMode) error {
	if info, err := root.Lstat(rel); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return nil
	}
	return root.MkdirAll(rel, perm)
}

// replaceFile puts a new regular file at rel holding what r reads. A link or
// file already there is removed, never written through.
func replaceFile(root *os.Root, rel string, r io.Reader, perm fs.FileMode) error {
	if err := root.MkdirAll(filepath.Dir(rel), 0o750); err != nil {
		return err
	}
	if err := root.Remove(rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	return errors.Join(err, f.Close())
}

// WriteFile replaces what is at the slash-separated path rel in the base with
// a file holding what r reads, without writing outside the base.
func WriteFile(baseDir, rel string, r io.Reader, perm fs.FileMode) error {
	root, err := os.OpenRoot(baseDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	at, err := resolveEntry(root, filepath.FromSlash(rel))
	if err != nil {
		return err
	}
	return replaceFile(root, at, r, perm)
}

// MakeDir makes the folder at the slash-separated path rel in the base, and
// the folders above it, without leaving the base. A link already at rel is
// left as it is.
func MakeDir(baseDir, rel string, perm fs.FileMode) error {
	root, err := os.OpenRoot(baseDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	at, err := resolveEntry(root, filepath.FromSlash(rel))
	if err != nil {
		return err
	}
	return makeDir(root, at, perm)
}
