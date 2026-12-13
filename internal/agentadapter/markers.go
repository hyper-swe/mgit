package agentadapter

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// replaceMarked replaces the text between begin and end markers (inclusive)
// in body with section, or appends section (separated by a blank line) when
// no marked block is present. Used to upsert generated blocks into
// user-owned files idempotently. Refs: MGIT-11.11.2, MGIT-11.11.3
func replaceMarked(body, begin, end, section string) string {
	start := strings.Index(body, begin)
	stop := strings.Index(body, end)
	if start >= 0 && stop > start {
		stop += len(end)
		return body[:start] + section + body[stop:]
	}
	if strings.TrimSpace(body) == "" {
		return section + "\n"
	}
	return strings.TrimRight(body, "\n") + "\n\n" + section + "\n"
}

// upsertMarkedFile reads path, replaces (or appends) the marked section,
// and writes it back, creating parent directories as needed. A path that
// is not a regular file (e.g. a directory) surfaces the read error rather
// than being clobbered. Refs: MGIT-11.11.2, MGIT-11.11.3
func upsertMarkedFile(path, begin, end, section string) error {
	existing, err := os.ReadFile(path) //nolint:gosec // worktree-owned generated file
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create dir for %s: %w", filepath.Base(path), err)
	}
	out := replaceMarked(string(existing), begin, end, section)
	if err := os.WriteFile(path, []byte(out), 0o600); err != nil { //nolint:gosec // worktree-owned generated file
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	return nil
}

// hasMarkedBlock reports whether the file at path holds a block's begin
// marker, with or without its end: a reader takes the text either way. A
// missing file holds none. Refs: HSWE-47.8.1
func hasMarkedBlock(path, begin string) (bool, error) {
	body, err := os.ReadFile(path) //nolint:gosec // worktree-owned generated file
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	return strings.Contains(string(body), begin), nil
}

// stripMarked returns body without any block between the begin and end
// markers. A block appended at the end also gives back the blank line that
// was added before it. found is false when body holds no block.
func stripMarked(body, begin, end string) (out string, found bool) {
	for {
		start := strings.Index(body, begin)
		if start < 0 {
			return body, found
		}
		// the end marker is the one after this begin: a stray one earlier
		// in the file must not hide the block
		stop := strings.Index(body[start:], end)
		if stop < 0 {
			return body, found
		}
		before, after := body[:start], strings.TrimPrefix(body[start+stop+len(end):], "\n")
		// one blank line between the neighbors, not two
		if strings.HasSuffix(before, "\n\n") {
			after = strings.TrimPrefix(after, "\n")
		}
		if after == "" && strings.HasSuffix(before, "\n\n") {
			before = strings.TrimSuffix(before, "\n")
		}
		body, found = before+after, true
	}
}

// stripMarkedFile removes the marked block from path. A regular file left
// with nothing but space held only the block, so it is removed; a symlink
// is kept and its target rewritten. A missing file or one with no block is
// left alone.
func stripMarkedFile(path, begin, end string) error {
	existing, err := os.ReadFile(path) //nolint:gosec // worktree-owned generated file
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	out, found := stripMarked(string(existing), begin, end)
	if !found {
		return nil
	}
	if info, lerr := os.Lstat(path); lerr == nil && info.Mode().IsRegular() && strings.TrimSpace(out) == "" {
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("remove %s: %w", filepath.Base(path), err)
		}
		return nil
	}
	if err := os.WriteFile(path, []byte(out), 0o600); err != nil { //nolint:gosec // worktree-owned generated file
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	return nil
}
