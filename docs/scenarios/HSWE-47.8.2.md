# Scenario · Removing a sandbox leaves the worktree's instruction files right (HSWE-47.8.2)

**Who.** A person whose worktree has a generated sandbox block in `CLAUDE.md` or `AGENTS.md`, and the next agent that reads those files.

1. **The user's text stays.** A begin marker with no end of its own, followed later by a generated block, is text. Removing or rewriting the block changes only the block.
2. **A linked pair is one file.** When `CLAUDE.md` or `AGENTS.md` is a symlink to the other, the block is taken out of the one file. If that file held only the block, the file and the link are both removed.
3. **Every teardown counts.** A sandbox removed by `mgit sandbox remove`, landed, reaped at its deadline or torn down when the daemon stops has its block taken out. The daemon does it, so no client has to be there.
4. **Only the worktree's files change.** A `CLAUDE.md` or `AGENTS.md` that resolves outside the worktree is left as it is, and a warning says so. The same goes for one that has another name (a hard link) or is not a regular file.

**Checks.** `TestStripMarked_AStrayBeginKeepsTheUsersText`, `TestReplaceMarked_AStrayBeginKeepsTheUsersText`, `TestRemoveSandboxBlocks_ASymlinkedPair`, `TestBuildSandboxService_ATeardownTakesTheBlockOut`, `TestRemoveSandboxBlocks_AFileOutsideTheWorktreeIsLeftAlone`, `TestRemoveSandboxBlocks_AFileWithAnotherNameIsLeftAlone`, `TestRemoveSandboxBlocks_APipeIsLeftAloneWithoutWaiting`.
