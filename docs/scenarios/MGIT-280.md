# MGIT-280: a tracked directory becomes a file

## What happens

1. A task has committed files under a directory `d`.
2. The directory is removed and a file named `d` takes its place.
3. The user runs `mgit add .` and `mgit commit`.

Before this change the commit failed with `build staged tree: lstat .../d/a: not a directory`: looking up a staged path under a file gives that error, and only "does not exist" was read as a deletion. Now both mean the path is gone. The commit holds the file `d` and none of the directory's entries.

## How it is checked

- A test with the built command commits a file in `d`, replaces `d` with a file, then runs `add .` and `commit`. It checks the task's diff and its squash patch, and runs `git fsck --strict` on the store where git is installed.
- Store tests do the same with a nested directory, add one path under the old directory by name (a file, and a directory), and check that a staging file naming a directory under it is still refused as a directory.
