# HSWE-47.8: removing a sandbox takes its generated blocks with it

## Situation

`mgit work --sandbox` and `mgit sandbox launch` write a generated block into the
worktree's `AGENTS.md` and `CLAUDE.md`. It tells an agent that its shell is
routed into a microVM and to stop if it finds itself on the host.

`mgit sandbox remove` left the block in place. A later agent in that worktree
read it, found itself on the host, and refused to start.

## Behaviour

- `mgit sandbox remove` takes the generated block out of `AGENTS.md` and
  `CLAUDE.md` in the sandbox's worktree.
- Text outside the block is kept as it was. A file that held only the block is
  removed; a symlink is kept.
- A remove that fails leaves both files alone.
- The routing hooks and shims are not changed by this.

## Checks

- `TestSandboxRemove_TakesTheGeneratedBlocksWithIt`
- `TestSandboxRemove_FailureLeavesTheBlocks`
