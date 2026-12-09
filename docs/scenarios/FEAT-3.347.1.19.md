# FEAT-3.347.1.19: concurrent `mgit work` does not queue behind file work

## Before

Six `mgit work` calls at once on a 1500-file project sometimes failed on
hosted macOS with `another mgit process is running: held by PID ... after 10s`
(job `147598091388`). The one locked step read git's committed tree, compared
the checkout with it and wrote a blob for every file, so each call waited for
all the file work of the calls ahead of it.

## After

1. With the lock held by someone else, adding a worktree for a new task still
   reads the committed tree and writes its blob, then is refused, having
   created no branch, no registration and no directory. —
   `TestWorktreeAdd_ForkBaseFileWork_DoesNotNeedTheRepoLock`
2. Under the lock there remain: reading the current base, writing one commit,
   creating the branch and registering the worktree.
3. The fork base holds the same files, and the same uncommitted paths are
   reported. — the existing `CommittedForkBase` and worktree tests
4. A task whose branch already exists, `--base` and `--include-uncommitted`
   behave as before.

The committed tree is now read when the call starts, not when its turn at the
lock comes. Git does not take mgit's lock, so the lock never held git's HEAD
still.

## Runs

- Test alone (commit `db4e8b1`): run `48145241983` fails scenario 1.
- With the change: the checks on the head.
- The timing failure itself has not been reproduced on demand.
