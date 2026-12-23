# Continue working after a sandbox commit

A command inside a sandbox changes a tracked file and creates a new one.
After the guest commit lands in the host worktree, the next command runs
without copying the same files back into the guest. A later host edit reaches
the guest, while a change made only in the guest stays there.

Use `mgit sandbox sync --task-id <id> --dry-run --json` to inspect changes
without applying them. The `guest_only` list names files added or edited
only in the guest. Check `truncated` and `guest_only_total` for a partial
list. Sync preserves these files; it does not commit them.

If both sides change a file differently, sync names the conflict and leaves
the files alone. Save the guest copy with
`mgit sandbox export --task-id <id> <guest-path> <host-path>` before
resolving the differences. Use `--force` only to discard conflicting guest
changes. Force does not help for a path whose reason says so.

Pipes, sockets and devices in the worktree are not copied into the sandbox,
and `mgit status` does not list them.
