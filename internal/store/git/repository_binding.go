package git

// BoundTask returns the task this repository is bound to, or "" when it is
// bound to none: the task in the worktree marker for a linked worktree, else
// the one the store records (a sandbox guest's private store). It is read from
// the repository so that every surface that writes through it sees the same
// binding. Refs: FR-16, MGIT-177.1
func (r *Repository) BoundTask() (string, error) {
	marker, isWorktree, err := ReadWorktreeMarker(r.root)
	if err != nil {
		return "", err
	}
	if isWorktree {
		return marker.Task, nil
	}
	return ReadBoundTaskInStore(r.MgitDir())
}
