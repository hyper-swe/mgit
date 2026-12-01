# FEAT-6.114.5: tracked files in the guest base commit

## What happens

1. A repository has an ignore rule, and a file the rule matches that was added to Git by force.
2. The user makes a task worktree and launches a sandbox on it.
3. Inside the guest, `git status` and `git diff` compare the files with the guest's base commit.

Before this change the base commit left the file out, so the guest did not show edits to it. Now the base commit holds every file the task's base commit tracks. An untracked file that the same rule matches is delivered and stays out of the base.

## How it is checked

The tests in `internal/sandboxd/staging` stage a worktree and read the files in the guest base commit. They cover:

- tracked files that match a rule at the top level, in an ignored directory and below a subdirectory, next to untracked files the same rules match;
- a tracked file that the worktree no longer holds, which stays out;
- an untracked, ignored file with the name of a tracked directory, which stays out;
- a task base that cannot be read, which stops the launch with an error.

The tests build the staged tree and read its repository. They do not boot a guest.
