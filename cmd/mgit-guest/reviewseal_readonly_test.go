package main

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func sealedCopyFixture(t *testing.T) string {
	t.Helper()
	dir := lease(t)
	sealedModes(t, dir)
	if err := os.Chmod(dir, 0550); err != nil { //nolint:gosec // G302: reproduce the required group-readable, non-writable lease directory.
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0700) }) //nolint:gosec // G302: owner needs traversal and write access for temporary directory cleanup.
	return dir
}

func TestReadonlyCopyRequiresExactShapeOwnershipAndReadOnlyError(t *testing.T) {
	for _, tc := range []struct {
		name            string
		owner, reviewer int
		change          string
		probe           error
		pass, wantProbe bool
	}{
		{"sealed", 11, 12, "", syscall.EROFS, true, true},
		{"created", 11, 12, "", nil, false, true},
		{"permission denied", 11, 12, "", syscall.EACCES, false, true},
		{"existing probe", 11, 12, "", syscall.EEXIST, false, true},
		{"same owner", 11, 11, "", syscall.EROFS, false, false},
		{"wrong owner", 11, 12, "owner", syscall.EROFS, false, false},
		{"wrong file mode", 11, 12, "file", syscall.EROFS, false, false},
		{"others may enter", 11, 12, "dir", syscall.EROFS, false, false},
		{"extra entry", 11, 12, "extra", syscall.EROFS, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := sealedCopyFixture(t)
			var err error
			switch tc.change {
			case "file":
				err = os.Chmod(filepath.Join(dir, "attestation.json"), 0640) //nolint:gosec // G302: exercise rejection of an owner-writable evidence file.
			case "dir":
				err = os.Chmod(dir, 0551) //nolint:gosec // G302: exercise rejection of traversal by other users.
			case "extra":
				if err = os.Chmod(dir, 0700); err == nil { //nolint:gosec // G302: temporarily restore owner-only access to create the unexpected entry.
					err = os.WriteFile(filepath.Join(dir, "unexpected"), nil, 0440) //nolint:gosec // G306: match the valid lease file mode so only the extra entry is invalid.
				}
				if err == nil {
					err = os.Chmod(dir, 0550) //nolint:gosec // G302: restore the required directory mode so only the extra entry is invalid.
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			owned := func(p string, uid, gid int) error {
				calls++
				if uid != 11 || gid != 22 || tc.change == "owner" {
					return errors.New("wrong identity")
				}
				return nil
			}
			probed := false
			err = checkReadonlyCopy(dir, tc.reviewer, tc.owner, 22, owned, func(string) error { probed = true; return tc.probe })
			if (err == nil) != tc.pass || probed != tc.wantProbe || (tc.pass && calls != 3) {
				t.Fatalf("error=%v probed=%v checked=%d", err, probed, calls)
			}
		})
	}
}
