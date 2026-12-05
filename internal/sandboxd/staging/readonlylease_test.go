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
	t.Cleanup(func() { _ = os.Chmod(dst, 0700) })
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
