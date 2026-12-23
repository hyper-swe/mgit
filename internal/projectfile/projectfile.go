// Package projectfile reads and writes the files mgit keeps for the user inside
// a project or a worktree: agent instructions, hook settings, generated docs.
//
// A project may link such a file, or its folder, to another place in the same
// project, and that keeps working. Nothing outside the project is read or
// written, and nothing in the repository or the mgit store is.
package projectfile

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"

	"github.com/hyper-swe/mgit/internal/store/gittree"
	"github.com/hyper-swe/mgit/internal/treefs"
)

// ErrReserved is returned when a link leads into the repository or the store.
var ErrReserved = errors.New("a link on this path leads into the repository or the mgit store")

// File is one file of a project. Close it after use.
type File struct {
	// Exists says whether the file was there, and Data is what it held.
	Exists bool
	Data   []byte
	// Linked says that the path leads to the file through a link.
	Linked bool

	tree      *treefs.Tree
	rel, name string // the path as asked for, and where it leads
}

// Open reads the file at the slash-separated path rel in the project at root. A
// missing file is no error; a folder or any other kind of entry is.
func Open(root, rel string) (*File, error) {
	tree, err := treefs.Open(root)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", rel, err)
	}
	f := &File{tree: tree, rel: rel}
	if err := f.read(); err != nil {
		return nil, errors.Join(fmt.Errorf("%s: %w", rel, err), tree.Close())
	}
	return f, nil
}

func (f *File) read() error {
	clean, err := treefs.Clean(f.rel)
	if err != nil {
		return err
	}
	if f.name, err = f.tree.Follow(clean); err != nil {
		return err
	}
	if gittree.ReservedPath(f.name) {
		return ErrReserved
	}
	f.Linked = f.name != clean
	f.Data, err = f.tree.ReadFile(f.name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	f.Exists = err == nil
	return err
}

// Write makes the file hold data. It makes missing folders and keeps the mode of
// a file that is there; a new one is the owner's only.
func (f *File) Write(data []byte) error {
	if err := f.tree.UpdateFile(f.name, bytes.NewReader(data), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", f.rel, err)
	}
	return nil
}

// Remove removes the file.
func (f *File) Remove() error {
	if err := f.tree.Remove(f.name); err != nil {
		return fmt.Errorf("remove %s: %w", f.rel, err)
	}
	return nil
}

// Close releases the project folder. It has nothing to save, so its error says
// nothing about the file.
func (f *File) Close() { _ = f.tree.Close() }

// Edit replaces what the file at rel holds with what edit makes of it. A missing
// file is made.
func Edit(root, rel string, edit func(old []byte) ([]byte, error)) error {
	f, err := Open(root, rel)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := edit(f.Data)
	if err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	return f.Write(data)
}
