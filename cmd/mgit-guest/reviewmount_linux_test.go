package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestReviewSealInvokesFinalMount(t *testing.T) {
	dir := lease(t)
	args := append([]string{"--readonly-mount"}, sealArgs(dir, 5)...)
	var diagnostic bytes.Buffer
	verified, mounted := false, false
	code := reviewSealAt(args, &diagnostic, func(string, int, int) error { return nil },
		func(string, int) error { verified = true; return nil }, dir,
		func(delivery string, seal func() error) error {
			if verified || delivery != "launch-image" {
				t.Fatal("wrong delivery or premature seal")
			}
			if err := seal(); err != nil {
				t.Fatal(err)
			}
			mounted = true
			return errors.New("injected remount failure")
		})
	if !verified || !mounted || code != 1 || !strings.Contains(diagnostic.String(), "injected remount failure") {
		t.Fatalf("missing final mount refusal: verified=%v mounted=%v code=%d: %s", verified, mounted, code, diagnostic.String())
	}
}

func TestWritableShareStopsBeforeRemount(t *testing.T) {
	dir := sealedCopyFixture(t)
	probed := false
	err := finishReviewMount("readonly-copy", func() error {
		return checkReadonlyCopy(dir, 12, 11, 5, func(string, int, int) error { return nil },
			func(string) error { probed = true; return nil })
	}, func() ([]byte, error) {
		return []byte("42 1 0:9 / /review rw - virtiofs work rw\n"), nil
	}, func(string, string, string, uintptr, string) error {
		t.Fatal("remount masked a writable share")
		return nil
	})
	if !probed || err == nil || !strings.Contains(err.Error(), "lease is writable") {
		t.Fatalf("expected host write refusal check, got %v", err)
	}
}

func TestFinalReviewMount(t *testing.T) {
	const rw = "42 1 0:9 / /review rw,nosuid,nodev,relatime - virtiofs work rw\n"
	ro := strings.Replace(rw, "rw,", "ro,", 1)
	for _, tc := range []struct {
		name, before, after string
		sealErr, mountErr   error
		order, want         string
	}{
		{"copy", rw, ro, nil, nil, "RSMR", ""},
		{"image", rw, ro, nil, nil, "RSMR", ""},
		{"lost flags", rw, strings.Replace(ro, ",nodev", "", 1), nil, nil, "RSMR", "lost mount options"},
		{"unsupported flag", strings.Replace(rw, "nodev", "unexpected", 1), ro, nil, nil, "R", "unexpected /review mount option"},
		{"unreadable", "", ro, nil, nil, "R", "read guest mount table"},
		{"missing", strings.Replace(rw, "/review", "/review2", 1), ro, nil, nil, "R", "missing"},
		{"duplicate", rw + rw, ro, nil, nil, "R", "duplicate"},
		{"already ro", ro, ro, nil, nil, "R", "before sealing"},
		{"wrong type", strings.Replace(rw, "virtiofs", "ext4", 1), ro, nil, nil, "R", "type"},
		{"failed seal", rw, ro, errors.New("writable share"), nil, "RS", "writable share"},
		{"busy", rw, ro, nil, unix.EBUSY, "RSM", "remount"},
		{"still rw", rw, rw, nil, nil, "RSMR", "read-only"},
		{"replaced", rw, "9" + ro, nil, nil, "RSMR", "changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			order := ""
			delivery := "readonly-copy"
			if tc.name == "image" {
				delivery = "launch-image"
			}
			read := func() ([]byte, error) {
				first := order == ""
				order += "R"
				row := tc.after
				if first {
					row = tc.before
				}
				if row == "" {
					return nil, unix.EIO
				}
				if delivery == "launch-image" {
					row = strings.Replace(row, "virtiofs work", "ext4 /dev/vdc", 1)
				}
				return []byte(row), nil
			}
			mount := func(src, target, typ string, flags uintptr, data string) error {
				order += "M"
				if target != "/review" || flags != unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV|unix.MS_RELATIME {
					t.Fatalf("wrong remount %q %#x", target, flags)
				}
				return tc.mountErr
			}
			err := finishReviewMount(delivery, func() error {
				order += "S"
				return tc.sealErr
			}, read, mount)
			if order != tc.order || (tc.want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("order %s, error %v", order, err)
			}
		})
	}
}
