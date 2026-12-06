//go:build linux || darwin

package basecache_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/sandboxd/basecache"
	"github.com/hyper-swe/mgit/internal/sandboxd/images"
)

// ownerOnlyBase builds a base the way a strict umask leaves one: nothing in it
// carries a bit for the group or for others. The modes are set explicitly, so
// the process umask decides nothing.
func ownerOnlyBase(t *testing.T, passwd string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "entry")
	for _, dir := range []string{"", "etc", "usr", "usr/bin"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, mode := range map[string]fs.FileMode{"etc/passwd": 0o600, "usr/bin/node": 0o700} {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(passwd), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func modeAndGroup(t *testing.T, path string) (fs.FileMode, int) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("%s: no numeric ids", path)
	}
	return info.Mode().Perm(), int(st.Gid)
}

func needsGroup(t *testing.T) int {
	t.Helper()
	gid := os.Getgid()
	if gid <= 0 {
		t.Skip("the grant is a no-op for the root group")
	}
	return gid
}

// The reviewer is a user of its own in the daemon's group, so the composed
// base has to grant that group read, and search where a directory or a program
// needs it. Nothing else changes: no bit for others, no write bit, nothing
// outside the base, and the digest the repository pinned.
// Refs: FEAT-3.347.1.13
func TestGrantReviewerAccess_TheGroupCanReadAndSearchTheBase(t *testing.T) {
	gid := needsGroup(t)
	root := ownerOnlyBase(t, "node:x:1000:1000::/home/node:/bin/sh\n")
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("not part of the base"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "etc", "link")); err != nil {
		t.Fatal(err)
	}
	before, err := images.TreeDigest(root)
	if err != nil {
		t.Fatal(err)
	}
	// The cache is also reached through a symlink to the entry.
	named := filepath.Join(t.TempDir(), "named")
	if err := os.Symlink(root, named); err != nil {
		t.Fatal(err)
	}

	for range 2 { // a cached base is granted again on every launch
		if err := basecache.GrantReviewerAccess(named, model.LibkrunReviewerUID, gid); err != nil {
			t.Fatal(err)
		}
	}

	for name, want := range map[string]fs.FileMode{
		"": 0o750, "etc": 0o750, "usr": 0o750, "usr/bin": 0o750,
		"etc/passwd": 0o640, "usr/bin/node": 0o750,
	} {
		mode, group := modeAndGroup(t, filepath.Join(root, name))
		if mode != want || group != gid {
			t.Errorf("%q: mode %o group %d, want %o group %d", name, mode, group, want, gid)
		}
	}
	if mode, _ := modeAndGroup(t, outside); mode != 0o600 {
		t.Errorf("a file outside the base was changed through a link: mode %o", mode)
	}
	after, err := images.TreeDigest(root)
	if err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Errorf("the grant changed the base digest: %s, was %s", after, before)
	}
}

// A reviewer that shares an id with a user of the image is that user. And a
// user list that cannot be read as a plain file cannot say the id is free.
// Either refuses, and changes nothing. Refs: FEAT-3.347.1.13
func TestGrantReviewerAccess_RefusesAnIDTheBaseUses(t *testing.T) {
	gid := needsGroup(t)
	taken := ownerOnlyBase(t, "svc:x:"+strconv.Itoa(model.LibkrunReviewerUID)+":1::/:/bin/sh\n")
	linked := ownerOnlyBase(t, "")
	passwd := filepath.Join(linked, "etc", "passwd")
	if err := os.Remove(passwd); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", passwd); err != nil {
		t.Fatal(err)
	}
	for name, root := range map[string]string{"the id is listed": taken, "the user list is a link": linked} {
		if err := basecache.GrantReviewerAccess(root, model.LibkrunReviewerUID, gid); err == nil {
			t.Errorf("%s: granted", name)
		}
		if mode, _ := modeAndGroup(t, root); mode != 0o700 {
			t.Errorf("%s: a refused base was changed: mode %o", name, mode)
		}
	}
}

// The root group is never granted anything. Refs: FEAT-3.347.1.13
func TestGrantReviewerAccess_NothingForTheRootGroup(t *testing.T) {
	root := ownerOnlyBase(t, "")
	if err := basecache.GrantReviewerAccess(root, model.LibkrunReviewerUID, 0); err != nil {
		t.Fatal(err)
	}
	if mode, _ := modeAndGroup(t, root); mode != 0o700 {
		t.Errorf("mode %o, want the base untouched", mode)
	}
}

// The grant keeps a file's set-id and sticky bits. The reviewer is launched
// with no_new_privs and no capabilities (internal/reviewlaunch), so running a
// set-id file gains it nothing, while the cached base is shared by every other
// launch of the same image, which still needs those bits. A change to drop them
// is a change to what every sandbox on that base can run, and fails here first.
// Refs: FEAT-3.347.1.16
func TestGrantReviewerAccess_KeepsTheSetIDAndStickyBits(t *testing.T) {
	gid := needsGroup(t)
	root := ownerOnlyBase(t, "node:x:1000:1000::/home/node:/bin/sh\n")
	setuid := filepath.Join(root, "usr", "bin", "su")
	setgid := filepath.Join(root, "usr", "bin", "wall")
	sticky := filepath.Join(root, "tmp")
	for path, mode := range map[string]fs.FileMode{
		setuid: 0o700 | fs.ModeSetuid,
		setgid: 0o700 | fs.ModeSetgid,
	} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(sticky, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sticky, 0o700|fs.ModeSticky); err != nil {
		t.Fatal(err)
	}

	if err := basecache.GrantReviewerAccess(root, model.LibkrunReviewerUID, gid); err != nil {
		t.Fatal(err)
	}

	for path, want := range map[string]fs.FileMode{
		setuid: 0o750 | fs.ModeSetuid,
		setgid: 0o750 | fs.ModeSetgid,
		sticky: 0o750 | fs.ModeSticky | fs.ModeDir,
	} {
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode(); got != want {
			t.Errorf("%s: mode %v, want %v", filepath.Base(path), got, want)
		}
	}
}
