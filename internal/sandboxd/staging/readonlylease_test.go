package staging

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestReadonlyLeaseStagesOnlySealedCopies(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	src := t.TempDir()
	dst := filepath.Join(t.TempDir(), "stage")
	for _, name := range []string{"attestation.json", "evidence.json"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := BuildReadonlyLease(src, dst); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dst, 0700) }) //nolint:gosec // G302: restore owner-only directory traversal and write access for cleanup.
	for name, want := range map[string]os.FileMode{"": 0550, "attestation.json": 0440, "evidence.json": 0440} {
		fi, err := os.Lstat(filepath.Join(dst, name))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != want {
			t.Fatalf("%s mode %o, want %o", name, fi.Mode().Perm(), want)
		}
	}
	if err := BuildReadonlyLease(src, dst); err == nil {
		t.Fatal("reused existing stage")
	}
}

// Staging refuses a lease with any file besides the two the host sealed, before
// it creates the stage, so another file never reaches the guest: one file too
// many, or two files where either name is wrong.
// Refs: FEAT-3.347.1.12.4
func TestReadonlyLeaseRefusesAnExtraFileBeforeStaging(t *testing.T) {
	for _, names := range [][]string{
		{"attestation.json", "evidence.json", "notes.txt"},
		{"attestation.json", "notes.txt"},
		{"a.json", "evidence.json"},
	} {
		src := t.TempDir()
		for _, name := range names {
			if err := os.WriteFile(filepath.Join(src, name), []byte(name), 0600); err != nil {
				t.Fatal(err)
			}
		}
		dst := filepath.Join(t.TempDir(), "stage")
		err := BuildReadonlyLease(src, dst)
		if err == nil || err.Error() != "unexpected lease contents" {
			t.Fatalf("lease %v: %v", names, err)
		}
		if _, err := os.Lstat(dst); !os.IsNotExist(err) {
			t.Fatalf("lease %v: the stage was created before the refusal: %v", names, err)
		}
	}
}

func TestReadonlyLeaseRefusesNonRegularEntryBeforeCopy(t *testing.T) {
	src := t.TempDir()
	if err := os.Mkdir(filepath.Join(src, "attestation.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "evidence.json"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "stage")
	err := BuildReadonlyLease(src, dst)
	if err == nil || err.Error() != "expected a regular lease file" {
		t.Fatalf("unexpected refusal: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "attestation.json")); !os.IsNotExist(err) {
		t.Fatalf("entry was not rejected before copy: %v", err)
	}
}
