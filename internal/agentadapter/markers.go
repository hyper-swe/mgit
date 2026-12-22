package agentadapter

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// replaceMarked replaces the text between begin and end markers (inclusive)
// in body with section, or appends section (separated by a blank line) when
// no marked block is present. Used to upsert generated blocks into
// user-owned files idempotently. Refs: MGIT-11.11.2, MGIT-11.11.3
func replaceMarked(body, begin, end, section string) string {
	if start, stop, ok := markedSpan(body, begin, end); ok {
		return body[:start] + section + body[stop:]
	}
	if strings.TrimSpace(body) == "" {
		return section + "\n"
	}
	return strings.TrimRight(body, "\n") + "\n\n" + section + "\n"
}

// markedSpan returns where the first block in body starts and stops. The end
// is the first end marker after a begin marker, and the start is the last
// begin marker before it: an earlier begin with no end of its own is the
// user's text. Refs: HSWE-47.8.2
func markedSpan(body, begin, end string) (start, stop int, ok bool) {
	first := strings.Index(body, begin)
	if first < 0 {
		return 0, 0, false
	}
	// an end marker before the first begin must not hide the block
	n := strings.Index(body[first:], end)
	if n < 0 {
		return 0, 0, false
	}
	return first + strings.LastIndex(body[first:first+n], begin), first + n + len(end), true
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
		start, stop, ok := markedSpan(body, begin, end)
		if !ok {
			return body, found
		}
		before, after := body[:start], strings.TrimPrefix(body[stop:], "\n")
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

// stripMarkedFile removes the marked block from path, a file at the top of a
// worktree. A regular file left with nothing but space held only the block, so
// it is removed; a symlink is kept and its target rewritten, unless it
// resolves outside the worktree. A file with another name, or one that is not a
// regular file, is left as it is and said so. A missing file or one with no
// block is left alone.
func stripMarkedFile(path, begin, end string) error {
	name := filepath.Base(path)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat %s: %w", name, err)
	}
	rel := name
	if info.Mode()&os.ModeSymlink != 0 {
		if rel, err = resolveWithin(filepath.Dir(path), path); err != nil || rel == "" {
			return err
		}
	}
	// every read and write goes through the worktree's root, so a link swapped
	// in after the check above still cannot lead out of it
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("open worktree of %s: %w", name, err)
	}
	defer func() { _ = root.Close() }()

	existing, err := readSole(root, rel, name)
	if err != nil {
		return err
	}
	out, found := stripMarked(string(existing), begin, end)
	if !found {
		return nil
	}
	if info.Mode().IsRegular() && strings.TrimSpace(out) == "" {
		if err := root.Remove(name); err != nil {
			return fmt.Errorf("remove %s: %w", name, err)
		}
		return nil
	}
	return writeSole(root, rel, name, out)
}

// openSole opens rel under root when it is a regular file with one name. Both
// are read from the open file, which is then the one read or written, so
// nothing put at the path afterwards changes the answer. Refs: HSWE-47.8.2
func openSole(root *os.Root, rel, name string, flag int) (*os.File, error) {
	f, err := root.OpenFile(rel, flag|nonBlocking, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", name, err)
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("it is not a regular file")
	}
	if err == nil {
		var names uint64
		if names, err = linkCount(f); err == nil && names > 1 {
			err = errors.New("it has more than one name")
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("%s left as it is: %w", name, err)
	}
	return f, nil
}

func readSole(root *os.Root, rel, name string) ([]byte, error) {
	f, err := openSole(root, rel, name, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	body, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	return body, nil
}

func writeSole(root *os.Root, rel, name, body string) error {
	f, err := openSole(root, rel, name, os.O_WRONLY)
	if err != nil {
		return err
	}
	err = f.Truncate(0)
	if err == nil {
		_, err = f.WriteString(body)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	return nil
}

// resolveWithin returns where the link at path leads, relative to dir. It is
// empty with no error when the link leads nowhere, and an error when it leads
// outside dir. Refs: HSWE-47.8.2
func resolveWithin(dir, path string) (string, error) {
	name := filepath.Base(path)
	target, err := filepath.EvalSymlinks(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", name, err)
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("resolve worktree of %s: %w", name, err)
	}
	rel, err := filepath.Rel(realDir, target)
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%s resolves outside the worktree: left as it is", name)
	}
	return rel, nil
}

// linksTo reports whether link is a symlink to the regular file target.
func linksTo(link, target string) bool {
	li, err := os.Lstat(link)
	if err != nil || li.Mode()&os.ModeSymlink == 0 {
		return false
	}
	ti, err := os.Lstat(target)
	if err != nil || !ti.Mode().IsRegular() {
		return false
	}
	resolved, err := os.Stat(link)
	return err == nil && os.SameFile(resolved, ti)
}

// stripLinkedPair strips one file known under two names. When the file held
// only the block it is removed, and the link to it goes too: nothing is left
// pointing nowhere. Refs: HSWE-47.8.2
func stripLinkedPair(link, target, begin, end string) error {
	if err := stripMarkedFile(target, begin, end); err != nil {
		return err
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		return nil
	}
	if err := os.Remove(link); err != nil {
		return fmt.Errorf("remove %s: %w", filepath.Base(link), err)
	}
	return nil
}
