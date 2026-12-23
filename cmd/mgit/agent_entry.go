package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/hyper-swe/mgit/internal/docs"
	"github.com/hyper-swe/mgit/internal/projectfile"
)

// mgit's agent instructions live in one file mgit owns, MGIT.md, reached by
// one pointer line in each instruction file. Each tool writes only its own
// file: when HYPERSWE.md exists, the other tool owns the entry point and
// links MGIT.md from it, so mgit adds no pointer of its own. Refs: HSWE-19.3
const (
	mgitDocFile   = "MGIT.md"
	hyperswedFile = "HYPERSWE.md"
	claudePointer = "@MGIT.md"
	agentsPointer = "This project uses mgit for task-tagged commits and sandboxed work; see MGIT.md for instructions."
	claudeDocName = "CLAUDE.md"
	agentsDocName = "AGENTS.md"
)

// writeAgentEntry writes MGIT.md and, unless HYPERSWE.md exists, one pointer
// line in CLAUDE.md and AGENTS.md. It only ever adds a line: a pointer the
// user placed is never moved or removed, and a repeat run adds nothing. A file
// that cannot be written does not keep the others from being written.
func writeAgentEntry(root string, out io.Writer) error {
	errs := []error{writeAgentDoc(root, out)}
	if _, err := os.Stat(filepath.Join(root, hyperswedFile)); err != nil {
		errs = append(errs,
			addPointerLine(root, claudeDocName, claudePointer),
			addPointerLine(root, agentsDocName, agentsPointer))
	}
	return errors.Join(errs...)
}

// writeAgentDoc makes MGIT.md hold the current instructions.
func writeAgentDoc(root string, out io.Writer) error {
	doc, err := projectfile.Open(root, mgitDocFile)
	if err != nil {
		return err
	}
	defer doc.Close()
	want := docs.AgentInstructions()
	if doc.Exists && string(doc.Data) == want {
		return nil
	}
	if err := doc.Write([]byte(want)); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "Wrote %s\n", filepath.Join(root, mgitDocFile))
	return nil
}

// addPointerLine appends line to the project's file name (creating it) unless a
// line equal to it is already there.
func addPointerLine(root, name, line string) error {
	file, err := projectfile.Open(root, name)
	if err != nil {
		return err
	}
	defer file.Close()
	existing := string(file.Data)
	for _, l := range strings.Split(existing, "\n") {
		if strings.TrimSpace(l) == line {
			return nil
		}
	}
	var next string
	switch {
	case existing == "":
		next = line + "\n"
	case strings.HasSuffix(existing, "\n"):
		next = existing + line + "\n"
	default:
		next = existing + "\n" + line
	}
	return file.Write([]byte(next))
}

// snapshotAgentFiles remembers MGIT.md, CLAUDE.md and AGENTS.md as they are,
// and returns a function that puts them back after a failed `mgit init`, which
// writes them ahead of the base. The rule is that nothing that was there
// before is ever removed: a file that did not exist is removed only if it is
// still one init could have made; one that was read (through a link inside the
// project, the file it leads to) is rewritten to those bytes if it changed; one
// that could not be read, or that a link puts outside the project, is left
// alone, since init wrote nothing in it.
func snapshotAgentFiles(root string) func() {
	names := []string{mgitDocFile, claudeDocName, agentsDocName}
	saved := make(map[string]*projectfile.File, len(names))
	for _, name := range names {
		if file, err := projectfile.Open(root, name); err == nil {
			file.Close()
			saved[name] = file
		}
	}
	return func() {
		for name, old := range saved {
			now, err := projectfile.Open(root, name)
			if err != nil {
				continue
			}
			switch {
			case old.Exists:
				if !now.Exists || !bytes.Equal(now.Data, old.Data) {
					_ = now.Write(old.Data)
				}
			case now.Exists && !now.Linked && !old.Linked:
				_ = now.Remove()
			}
			now.Close()
		}
	}
}
