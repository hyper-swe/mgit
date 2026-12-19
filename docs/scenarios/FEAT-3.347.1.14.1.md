# FEAT-3.347.1.14.1 — a libkrun review launch shares nothing writable

A review guest reads the lease it was given. On libkrun the guest reaches host directories through virtiofs shares, so the host
decides what the guest can write by how it adds each share.

## Scenarios

1. A review launch adds the guest root and the lease read-only. It does so even when the launch config asks for a writable root.
2. A developer launch keeps a writable worktree, and its root stays as the config says.

## Evidence

- The test follows a launch config through the VM spec the child process decodes to the shares the context is given, and lists all
  of them: `TestLaunchShares_ReviewLaunchHasNoWritableShare`.
- Before the change, `review` and `review_asked_for_a_writable_root` fail and `developer` passes. The first commit of the branch
  holds the test alone, so removing the change fails the same two cases.

## Delivery

Linux libkrun must confirm read-only delivery. The guest checks the sealed copy at
`/review` before the reviewer starts. macOS libkrun does not offer this delivery method.
