//go:build linux || darwin

package basecache

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// GrantReviewerAccess lets the group gid read and search the composed base at
// root, for a reviewer that runs as uid, a user of its own. Every directory
// and file gets the group and its read bit; a directory, and a file anyone may
// execute, also gets the search bit. Nothing else is added: no bit for others
// and no write bit. Links are neither followed nor changed. The base's content
// digest does not read these bits, so a pinned base stays itself.
//
// It refuses a base whose user list names uid, or cannot be read as a plain
// file, and then changes nothing. The root group is never granted anything.
// Refs: FEAT-3.347.1.13
func GrantReviewerAccess(root string, uid, gid int) error {
	if gid <= 0 {
		return nil
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("base cache: grant the reviewer %s: %w", root, err)
	}
	if err := idIsFree(resolved, uid); err != nil {
		return fmt.Errorf("base cache: grant the reviewer %s: %w", root, err)
	}
	err = filepath.WalkDir(resolved, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return nil
		}
		return grantGroup(path, gid)
	})
	if err != nil {
		return fmt.Errorf("base cache: grant the reviewer %s: %w", root, err)
	}
	return nil
}

// idIsFree refuses a base whose /etc/passwd lists uid. A base with no user
// list names nobody. etc must be a directory and passwd a regular file: a link
// in either place would answer from outside the base.
func idIsFree(root string, uid int) error {
	for _, part := range []struct {
		name string
		kind fs.FileMode
	}{{"etc", fs.ModeDir}, {filepath.Join("etc", "passwd"), 0}} {
		info, err := os.Lstat(filepath.Join(root, part.name))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode().Type() != part.kind {
			return fmt.Errorf("the base's %s is not what it should be (%s), so whether user id %d is free cannot be read",
				part.name, info.Mode().Type(), uid)
		}
	}
	f, err := os.Open(filepath.Join(root, "etc", "passwd")) //nolint:gosec // a regular file inside the base, checked above
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		fields := strings.Split(lines.Text(), ":")
		if len(fields) > 2 && fields[2] == strconv.Itoa(uid) {
			return fmt.Errorf("the base's user %q already has the reviewer's id %d", fields[0], uid)
		}
	}
	return lines.Err()
}

// grantGroup gives one directory or regular file to the group gid.
func grantGroup(path string, gid int) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%s: no numeric ids", path)
	}
	keep := info.Mode() & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky)
	want := keep | 0o040
	if info.IsDir() || keep&0o111 != 0 {
		want |= 0o010
	}
	regroup := int(st.Gid) != gid
	if regroup {
		if err := os.Lchown(path, -1, gid); err != nil {
			return err
		}
	}
	// A change of group clears the set-id bits, so the mode is set again.
	if regroup || want != keep {
		return os.Chmod(path, want)
	}
	return nil
}
