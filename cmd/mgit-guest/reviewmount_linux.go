package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func sealReviewMount(delivery string, seal func() error) error {
	return finishReviewMount(delivery, seal, func() ([]byte, error) {
		return os.ReadFile("/proc/self/mountinfo")
	}, unix.Mount)
}

// This protects the reviewer and prevents accidental writes, not a privileged
// remount by guest root. Never mask the host-share check with a guest ro flag.
func finishReviewMount(delivery string, seal func() error, read func() ([]byte, error),
	mount func(string, string, string, uintptr, string) error) error {
	fs := "ext4"
	if delivery == "readonly-copy" {
		fs = "virtiofs"
	}
	before, err := reviewMountInfo(read, fs)
	if err != nil {
		return err
	}
	if before.flags&unix.MS_RDONLY != 0 {
		return errors.New("/review already read-only before sealing; cannot verify delivery")
	}
	if err := seal(); err != nil {
		return err
	}
	flags := before.flags | unix.MS_BIND | unix.MS_REMOUNT | unix.MS_RDONLY
	if err := mount("", "/review", "", flags, ""); err != nil {
		return fmt.Errorf("remount /review read-only: %w", err)
	}
	after, err := reviewMountInfo(read, fs)
	if err != nil {
		return err
	}
	if after.id != before.id {
		return errors.New("/review mount changed during sealing")
	}
	if after.flags&unix.MS_RDONLY == 0 {
		return errors.New("/review is not read-only after sealing")
	}
	if after.flags&before.flags != before.flags {
		return errors.New("/review lost mount options during sealing")
	}
	return nil
}

type reviewMount struct {
	id    string
	flags uintptr
}

func reviewMountInfo(read func() ([]byte, error), fs string) (reviewMount, error) {
	var m reviewMount
	raw, err := read()
	if err != nil {
		return m, fmt.Errorf("read guest mount table: %w", err)
	}
	for _, row := range strings.Split(string(raw), "\n") {
		left, right, ok := strings.Cut(row, " - ")
		f := strings.Fields(left)
		if len(f) < 5 || f[4] != "/review" {
			continue
		}
		if m.id != "" {
			return m, errors.New("duplicate /review mount")
		}
		r := strings.Fields(right)
		if !ok || len(f) < 6 || len(r) != 3 || r[0] != fs {
			return m, errors.New("unexpected /review mount type or format")
		}
		m.id = f[0]
		// Field six describes this mount, not the underlying superblock.
		opts := strings.Split(f[5], ",")
		if opts[0] != "rw" && opts[0] != "ro" {
			return m, errors.New("missing /review mount mode")
		}
		if opts[0] == "ro" {
			m.flags = unix.MS_RDONLY
		}
		for _, opt := range opts[1:] {
			flag, known := map[string]uintptr{
				"nosuid": unix.MS_NOSUID, "nodev": unix.MS_NODEV, "noexec": unix.MS_NOEXEC,
				"noatime": unix.MS_NOATIME, "nodiratime": unix.MS_NODIRATIME,
				"relatime": unix.MS_RELATIME, "nosymfollow": unix.MS_NOSYMFOLLOW,
			}[opt]
			if !known {
				return m, fmt.Errorf("unexpected /review mount option %q", opt)
			}
			m.flags |= flag
		}
	}
	if m.id == "" {
		return m, errors.New("missing /review mount")
	}
	return m, nil
}
