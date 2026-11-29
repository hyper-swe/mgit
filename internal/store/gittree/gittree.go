// Package gittree guards reads of recorded git trees.
package gittree

import (
	"fmt"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/storer"
)

// maxDepth mirrors the depth at which go-git's own tree walker gives up.
const maxDepth = 1024

// Check reports the first directory under tree that cannot be read from s. A
// nil tree is the empty tree.
//
// go-git's tree walker reports a directory it cannot load as the end of the
// walk (io.EOF). Everything built on that walker (the walker itself, a tree's
// file iterator and tree diffs) then answers from the entries it had read, with
// no error: a checkout would delete the files listed after that directory, and
// a commit would drop them. A caller must run Check before it acts on what one
// of those reads returned.
//
// Refs: HSWE-49
func Check(s storer.EncodedObjectStorer, tree *object.Tree) error {
	if tree == nil {
		return nil
	}
	c := checker{store: s, done: map[plumbing.Hash]bool{}}
	return c.check(tree, "", 0)
}

// checker remembers the directories already read in full, so one shared by
// several paths is read once.
type checker struct {
	store storer.EncodedObjectStorer
	done  map[plumbing.Hash]bool
}

func (c checker) check(tree *object.Tree, prefix string, depth int) error {
	if depth > maxDepth {
		return object.ErrMaxTreeDepth
	}
	for _, entry := range tree.Entries {
		if entry.Mode != filemode.Dir || c.done[entry.Hash] {
			continue
		}
		name := prefix + entry.Name
		sub, err := object.GetTree(c.store, entry.Hash)
		if err != nil {
			return fmt.Errorf("directory %q cannot be read (tree %s): %w", name, entry.Hash, err)
		}
		if err := c.check(sub, name+"/", depth+1); err != nil {
			return err
		}
		c.done[entry.Hash] = true
	}
	return nil
}
