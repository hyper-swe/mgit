# `mgit doctor` reports a sandbox block that has no sandbox

A generated block in `AGENTS.md` or `CLAUDE.md` tells an agent that its shell
runs in a microVM. If it stays after the sandbox is gone, the agent's commands
run on the host while the file says otherwise.

1. In a repository or one of its task worktrees, leave a generated sandbox
   block in `AGENTS.md` with no sandbox bound there.
2. Run `mgit doctor`.
3. The `worktree/sandbox-block` row reads as differing, names the file, and
   says to delete the block or launch a sandbox there again. The exit code does
   not change.
4. With the sandbox bound, or with no block, the row is ok. With no block, no
   daemon is asked. With a block and no daemon answer, the row reads not
   checked.

The check reads the repository root and the worktrees mgit records. A block
with a begin marker and no end marker counts as a block.

Before the change the row did not exist:
`TestDoctor_SandboxBlockWithoutASandbox` failed in the test job of run
49120184511 at `0f0ea37d`. The begin-marker-only case failed by itself in run
49124169307 at `91e81141`.
