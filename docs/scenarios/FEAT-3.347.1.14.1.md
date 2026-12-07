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

## Not covered

A review guest does not yet run on libkrun: `reviewguest.Provision` still refuses that backend. The in-guest seal on a read-only
share, and a run in a real libkrun guest, are separate work.
