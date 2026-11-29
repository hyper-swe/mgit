# A directory in a recorded tree cannot be read

## Before

A recorded tree names a subdirectory that the object store cannot load. The
git library's tree walk treats that as the end of the walk, so a reader got the
files listed before the directory and no error. For example, a checkout of such
a commit removed the files listed after the directory from the working folder,
and a commit on top of it did not record them.

## Now

The operation fails and names the directory:

    directory "dir" cannot be read (tree <hash>): object not found

- Checkout, fast-forward, delivered fast-forward and merge leave the branch
  and the working files as they were.
- A commit on such a tip is refused.
- Diffs, patches, diff statistics, the conflict scan, squash, tree listing,
  materializing a branch and restoring a snapshot return the error. Restore
  and materialize write nothing first.
- Reading the project's own committed files returns the error.
- The branch scope check returns the error.
- The sandbox landing path check refuses the landed tree.

Tree listing now also returns an error for an entry it refuses, where it used
to stop there and return the entries before it.

## If you see this error

The store or the project's git objects are incomplete. Restore the missing
object, for example from another clone or a backup, and run the operation
again.

## Not covered

- The file count shown in the snapshot list is still counted from what can be
  read. Restoring that snapshot returns the error.
- A tree that is damaged in this way is not repaired.

Tests: `internal/store/gittree`, and `unreadable_directory_test.go` in
`internal/store/git`, `internal/store/gitref`, `internal/sandboxd/land` and
`internal/branchguard`.

Refs: HSWE-49
