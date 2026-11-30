# FEAT-3.347.12: launch refuses a guest base the daemon cannot boot

## What happens

1. A user's daemon links one backend, and the repository has a registered guest base of the other shape. A plain Linux build of the daemon is the firecracker one, and `mgit sandbox base from` registers a directory.
2. `mgit sandbox launch` exits with an error that names the backend, the base's shape and the way out. No sandbox is registered, so the task and the worktree stay free.
3. After the pair is fixed, by installing an image the backend boots or by running a daemon that boots the base, the same launch succeeds.

Before this change, launch reported success and the first command was what refused.

## The rule

The answer comes from the same check the boot uses, so the two cannot disagree. The daemon asks it through the wrapper that applies the host-wide ceiling. A backend that does not offer the check behaves as before. A base that cannot be resolved is not judged at registration: the boot reports why.

`mgit doctor` reports the same pair in its `base/boots` row.
