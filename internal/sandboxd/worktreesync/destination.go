package worktreesync

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"

	"github.com/hyper-swe/mgit/internal/store/gittree"
	"github.com/hyper-swe/mgit/internal/treefs"
)

// checkDestinations looks at the guest's tree as it is now and moves every
// path the plan must not write out of the plan and into its conflicts, before
// anything is written. A refused path stays refused under --force: force
// discards guest edits, it does not write to another place. So where only a guest
// edit is in the way of a path, that edit is the conflict and the path is not:
// the check counts a file that force would delete as deleted.
//
// guest is the listing the plan was computed from.
func checkDestinations(guestTree string, plan Plan, guest Manifest) (Plan, error) {
	tree, err := treefs.Open(guestTree)
	if errors.Is(err, fs.ErrNotExist) {
		return plan, nil // nothing is there yet, so nothing is in the way
	}
	if err != nil {
		return plan, fmt.Errorf("worktree sync: open the guest tree: %w", err)
	}
	defer func() { _ = tree.Close() }()

	c := destinationCheck{tree: tree, guest: guest, deleted: map[string]bool{}, folded: map[string][]string{}, folders: folderNames{tree: tree}}
	for _, path := range plan.Delete {
		c.goes(path)
	}
	for _, conflict := range plan.Conflicts {
		if conflict.HostAbsent {
			c.goes(conflict.Path)
		}
	}
	refused := map[string]Conflict{}
	check := func(paths []string, look func(string) (Reason, error), hostAbsent bool) error {
		for _, path := range paths {
			reason, err := look(path)
			if err != nil {
				return fmt.Errorf("worktree sync: check %s: %w", path, asUnsafe(err))
			}
			if reason != "" {
				refused[path] = Conflict{Path: path, Reason: reason, HostAbsent: hostAbsent, Fixed: true}
			}
		}
		return nil
	}
	if err := check(plan.Update, c.update, false); err != nil {
		return plan, err
	}
	if err := check(plan.Delete, c.remove, true); err != nil {
		return plan, err
	}
	return plan.refuse(refused), nil
}

// refuse returns the plan with the given paths as conflicts only.
func (p Plan) refuse(refused map[string]Conflict) Plan {
	if len(refused) == 0 {
		return p
	}
	keep := func(paths []string) []string {
		var out []string
		for _, path := range paths {
			if _, no := refused[path]; !no {
				out = append(out, path)
			}
		}
		return out
	}
	p.Update, p.Delete = keep(p.Update), keep(p.Delete)
	var conflicts []Conflict
	for _, c := range p.Conflicts {
		if _, no := refused[c.Path]; !no {
			conflicts = append(conflicts, c)
		}
	}
	for _, c := range refused {
		conflicts = append(conflicts, c)
	}
	sort.Slice(conflicts, func(i, j int) bool { return conflicts[i].Path < conflicts[j].Path })
	p.Conflicts = conflicts
	return p
}

// destinationCheck answers for one plan. Its methods return the reason a path
// is refused, or "" when it is fine.
type destinationCheck struct {
	tree    *treefs.Tree
	guest   Manifest
	deleted map[string]bool
	folded  map[string][]string // the deleted paths by gittree.Fold
	folders folderNames
}

func (c destinationCheck) goes(path string) {
	c.deleted[path] = true
	key := gittree.Fold(path)
	c.folded[key] = append(c.folded[key], path)
}

// folderNames finds folders that the disk holds under another spelling.
type folderNames struct {
	tree *treefs.Tree
	seen map[string]string
}

// other returns the topmost folder of path that the disk spells differently, as
// it is spelled there, or "".
func (f *folderNames) other(path string) (string, error) {
	for i, char := range path {
		if char != '/' {
			continue
		}
		name, known := f.seen[path[:i]]
		if !known {
			found, folder, err := f.tree.Spelling(path[:i])
			if err != nil {
				return "", err
			}
			if folder {
				name = found
			}
			if f.seen == nil {
				f.seen = map[string]string{}
			}
			f.seen[path[:i]] = name
		}
		if name != "" {
			return name, nil
		}
	}
	return "", nil
}

// removeRenamedFolders removes the folders of path that the disk holds under
// another spelling, so that path can be written as it is spelled. The check has
// allowed only folders the deletions have emptied.
func (f *folderNames) removeRenamedFolders(path string) error {
	name, err := f.other(path)
	if err != nil || name == "" {
		return err
	}
	f.seen = nil
	return f.tree.RemoveFolder(name)
}

func (c destinationCheck) remove(path string) (Reason, error) {
	_, reason, err := c.look(path)
	return reason, err
}

func (c *destinationCheck) update(path string) (Reason, error) {
	renamed, err := c.folders.other(path)
	if err != nil {
		return "", err
	}
	if renamed != "" {
		// The folder goes when the deletions have emptied it, and path is new.
		reason, err := c.folder(renamed)
		if reason != "" {
			reason = ReasonFolderSpelled
		}
		return reason, err
	}
	info, reason, err := c.look(path)
	if err != nil || reason != "" || info == nil {
		return reason, err
	}
	if info.IsDir() {
		if name, _, err := c.tree.Spelling(path); err != nil {
			return "", err
		} else if name != "" {
			path = name
		}
		return c.folder(path)
	}
	if _, listed := c.guest[path]; listed || c.goesFirst(path, info) {
		return "", nil
	}
	return ReasonNotListed, nil
}

// look describes the entry at path, or returns nil when there is none.
func (c destinationCheck) look(path string) (fs.FileInfo, Reason, error) {
	info, err := c.tree.Lstat(path)
	var parent *treefs.ParentError
	switch {
	case err == nil:
		return info, "", nil
	case errors.Is(err, fs.ErrNotExist):
		return nil, "", nil
	case !errors.As(err, &parent):
		return nil, "", err
	}
	// The host replaced this entry with a folder, and the guest still has it
	// as it was delivered: it is deleted before the folder is written.
	if at, err := c.tree.Lstat(parent.Folder); err == nil && c.goesFirst(parent.Folder, at) {
		return nil, "", nil
	}
	return nil, ReasonFolderReplaced, nil
}

// goesFirst reports whether the entry at path is one the plan deletes. On some
// disks that may be under another spelling.
func (c destinationCheck) goesFirst(path string, info fs.FileInfo) bool {
	if c.deleted[path] {
		return true
	}
	for _, d := range c.folded[gittree.Fold(path)] {
		if other, err := c.tree.Lstat(d); err == nil && os.SameFile(info, other) {
			return true
		}
	}
	return false
}

// folder allows a file or link to take the place of a folder in which there is
// nothing, at any depth, but files the plan deletes.
func (c destinationCheck) folder(path string) (Reason, error) {
	names, err := c.tree.ReadDir(path)
	if err != nil {
		return "", err
	}
	for _, name := range names {
		child := path + "/" + name
		if c.deleted[child] {
			continue
		}
		info, err := c.tree.Lstat(child)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return ReasonFolderInGuest, nil
		}
		if reason, err := c.folder(child); err != nil || reason != "" {
			return reason, err
		}
	}
	return "", nil
}
