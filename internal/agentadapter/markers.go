package agentadapter

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/hyper-swe/mgit/internal/projectfile"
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

// upsertMarkedFile replaces (or appends) the marked section in the worktree's
// file rel, creating the file and its folder as needed. A path that is not a
// regular file (e.g. a directory), or leads out of the worktree, is an error
// and nothing is written. Refs: MGIT-11.11.2, MGIT-11.11.3
func upsertMarkedFile(worktreePath, rel, begin, end, section string) error {
	return projectfile.Edit(worktreePath, rel, func(old []byte) ([]byte, error) {
		return []byte(replaceMarked(string(old), begin, end, section)), nil
	})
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

// stripMarkedFile removes the marked block from the worktree's file rel. A
// file left with nothing but space held only the block, so it is removed; one
// reached through a link is kept and rewritten. A missing file or one with no
// block is left alone.
func stripMarkedFile(worktreePath, rel, begin, end string) error {
	file, err := projectfile.Open(worktreePath, rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // the worktree itself is gone
	}
	if err != nil {
		return err
	}
	defer file.Close()
	out, found := stripMarked(string(file.Data), begin, end)
	switch {
	case !found:
		return nil
	case !file.Linked && strings.TrimSpace(out) == "":
		return file.Remove()
	}
	return file.Write([]byte(out))
}
