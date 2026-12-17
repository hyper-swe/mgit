package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"syscall"

	"github.com/hyper-swe/mgit/internal/reviewlaunch"
)

// reviewSeal hands the lease to the reviewer's group without handing the
// reviewer ownership of anything:
//
//	mgit-guest review-seal --gid N <lease-dir>
//
// The directory and the files in it become root-owned with group N, the
// directory 0750 and the files 0440. The reviewer can read what it was given,
// and because it owns none of it, it cannot change a mode or an owner back.
// It runs as root, before the reviewer starts. Refs: FEAT-3.347.1, MGIT-333
func reviewSeal(args []string, stderr io.Writer) int {
	return reviewSealWith(args, stderr, os.Chown, ownedByRootWithGroup)
}

// sealAndReport states the guest's ptrace_scope after a seal that took, on an
// output the reviewer, which has not been started yet, never writes to. It
// returns the seal's own exit status. Refs: FEAT-3.347.1.2
func sealAndReport(code int, stdout io.Writer, scope func() string) int {
	if code == 0 {
		_, _ = io.WriteString(stdout, reviewlaunch.PtraceScopeLine(scope()))
	}
	return code
}

// reviewSealWith is reviewSeal with the ownership change and the on-disk owner
// check injected, so the rule that a seal is checked after it is made is testable
// by a user who cannot change owners.
func reviewSealWith(args []string, stderr io.Writer, chown func(path string, uid, gid int) error, owned func(path string, gid int) error) int {
	return reviewSealAt(args, stderr, chown, owned, "/review", sealReviewMount)
}

// Inject the fixed guest destination and finalizer together so tests can
// exercise the full command with a temporary lease and no mount privileges.
func reviewSealAt(args []string, stderr io.Writer, chown func(string, int, int) error, owned func(string, int) error,
	target string, finalize func(string, func() error) error) int {
	fs := flag.NewFlagSet("review-seal", flag.ContinueOnError)
	fs.SetOutput(stderr)
	gid := fs.Int("gid", 0, "the reviewer's group id (above zero)")
	delivery := fs.String("delivery", "launch-image", "how the host delivered the lease")
	readOnly := fs.Bool("readonly-mount", false, "make the review mount read-only after sealing")
	reviewerUID := fs.Int("uid", -1, "reviewer user id")
	ownerUID := fs.Int("owner-uid", -1, "host lease owner user id")
	evidence := fs.String("evidence-sha256", "", "the sha256 the attestation names for evidence.json")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *gid <= 0 || fs.NArg() != 1 || !evidenceHex.MatchString(*evidence) {
		fmt.Fprintln(stderr, "review-seal: --gid N (above zero), --evidence-sha256 (64 hex digits) and one lease directory are required")
		return 2
	}
	// What the guest was built from must be what the host checked: a lease
	// changed between that check and this image is refused before anything is
	// handed to the reviewer.
	if err := checkEvidence(fs.Arg(0), *evidence); err != nil {
		fmt.Fprintln(stderr, "review-seal:", err)
		return 1
	}
	if *delivery != "readonly-copy" && *delivery != "launch-image" {
		fmt.Fprintln(stderr, "review-seal: unknown lease delivery")
		return 2
	}
	seal := func() error {
		if *delivery == "readonly-copy" {
			return checkReadonlyCopy(fs.Arg(0), *reviewerUID, *ownerUID, *gid, copyOwner, probeCopy)
		}
		if err := sealLease(fs.Arg(0), *gid, chown); err != nil {
			return err
		}
		return verifySealed(fs.Arg(0), *gid, owned)
	}
	var err error
	if *readOnly {
		if fs.Arg(0) != target {
			fmt.Fprintln(stderr, "review-seal: expected /review")
			return 1
		}
		err = finalize(*delivery, seal)
	} else {
		err = seal()
	}
	if err != nil {
		fmt.Fprintln(stderr, "review-seal:", err)
		return 1
	}
	return 0
}

// sealLease does the work with the ownership change injected, so the rules are
// testable without root.
func sealLease(dir string, gid int, chown func(path string, uid, gid int) error) error {
	if gid <= 0 {
		return errors.New("the reviewer's group id must be above zero")
	}
	files, err := leaseFiles(dir)
	if err != nil {
		return err
	}
	for _, p := range files {
		if err := chown(p, 0, gid); err != nil {
			return err
		}
		if err := os.Chmod(p, 0o440); err != nil { //nolint:gosec // group-readable on purpose: the reviewer reads through its group
			return err
		}
	}
	if err := chown(dir, 0, gid); err != nil {
		return err
	}
	return os.Chmod(dir, 0o750) //nolint:gosec // group may enter and read; nobody but root may write
}

// leaseFiles checks the lease has the expected shape (a real directory holding
// a few regular files) and lists the files to seal.
func leaseFiles(dir string) ([]string, error) {
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("the lease is not a directory")
	}
	ents, err := os.ReadDir(dir)
	if err != nil || len(ents) == 0 || len(ents) > 9 {
		return nil, errors.New("the lease must hold a few regular files")
	}
	var files []string
	for _, e := range ents {
		if isLostAndFound(dir, e) {
			continue
		}
		p := filepath.Join(dir, e.Name())
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file", e.Name())
		}
		files = append(files, p)
	}
	return files, nil
}

// verifySealed checks the owner and the mode of the directory and of every file in it.
func verifySealed(dir string, gid int, owned func(path string, gid int) error) error {
	if err := owned(dir, gid); err != nil {
		return err
	}
	if err := hasMode(dir, 0o750); err != nil {
		return err
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if isLostAndFound(dir, e) {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if err := owned(p, gid); err != nil {
			return err
		}
		if err := hasMode(p, 0o440); err != nil {
			return err
		}
	}
	return nil
}

// hasMode fails unless path has exactly the permission bits a seal sets.
func hasMode(path string, want os.FileMode) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if fi.Mode().Perm() != want {
		return fmt.Errorf("%s has mode %04o, the seal sets %04o", filepath.Base(path), fi.Mode().Perm(), want)
	}
	return nil
}

// lostFoundRootOwned says whether a lost+found is owned by uid 0. It is a
// variable so the rule can be tested by a user who cannot make a root-owned one.
var lostFoundRootOwned = isRootOwned

// checkReadonlyCopy never adjusts the staged lease. Its two regular files
// and their directory must already have exactly the declared owner and modes.
func checkReadonlyCopy(dir string, reviewer, owner, gid int, ownership func(string, int, int) error, probe func(string) error) error {
	if reviewer <= 0 || owner < 0 || reviewer == owner || gid <= 0 {
		return errors.New("the read-only lease requires a distinct reviewer and a known owner and group")
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return errors.New("expected a real lease directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) != 2 || entries[0].Name() != "attestation.json" || entries[1].Name() != "evidence.json" {
		return errors.New("the read-only lease must contain only attestation.json and evidence.json")
	}
	check := func(p string, mode os.FileMode) error {
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if fi.Mode() != mode {
			return fmt.Errorf("unexpected mode on %s", filepath.Base(p))
		}
		return ownership(p, owner, gid)
	}
	if err := check(dir, os.ModeDir|0550); err != nil {
		return err
	}
	for _, e := range entries {
		if err := check(filepath.Join(dir, e.Name()), 0440); err != nil {
			return err
		}
	}
	if err := probe(dir); !errors.Is(err, syscall.EROFS) {
		if err != nil {
			return fmt.Errorf("cannot confirm read-only delivery: %w", err)
		}
		return errors.New("the delivered lease is writable")
	}
	return nil
}

func probeCopy(dir string) error {
	f, err := os.OpenFile(filepath.Join(dir, ".review-seal-probe"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600) //nolint:gosec // fixed name in a validated staged lease
	if err != nil {
		return err
	}
	// Successful creation always means refusal, irrespective of close errors.
	_ = f.Close()
	return nil
}

// isLostAndFound reports whether e is the directory a filesystem keeps at its
// root: named exactly lost+found, a real directory (not a link), empty, and
// mode 0700, owned by root. A volume delivered as an image has one; it is the filesystem's and
// stays root-owned 0700. Anything else by that name is not it.
func isLostAndFound(dir string, e os.DirEntry) bool {
	if e.Name() != "lost+found" {
		return false
	}
	p := filepath.Join(dir, e.Name())
	fi, err := os.Lstat(p)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() || fi.Mode().Perm() != 0o700 || !lostFoundRootOwned(p) {
		return false
	}
	inside, err := os.ReadDir(p)
	return err == nil && len(inside) == 0
}

var evidenceHex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// checkEvidence fails unless dir/evidence.json is a regular file whose sha256
// is want.
func checkEvidence(dir, want string) error {
	p := filepath.Join(dir, "evidence.json")
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return errors.New("the lease has no evidence.json to check")
	}
	b, err := os.ReadFile(p) //nolint:gosec // a fixed name inside the lease
	if err != nil {
		return errors.New("the evidence cannot be read")
	}
	h := sha256.Sum256(b)
	if hex.EncodeToString(h[:]) != want {
		return errors.New("the evidence is not the one the attestation names")
	}
	return nil
}
