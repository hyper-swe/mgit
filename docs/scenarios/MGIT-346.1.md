# MGIT-346.1: Start a task from a frozen Git commit

You selected commit A for a task. By the time the task starts, the source checkout is at commit B and has staged, unstaged, and untracked changes. To create the task from A without disturbing that work, pass A’s full Git commit ID and a new destination:

```sh
mgit worktree add ../task --task-id frozen-source --git-commit "$commit_a" --json
```

**Before:** The checkout-built binary rejected `--git-commit`; no worktree was created from A. [E2E run 46212930937](https://github.com/hyper-swe/mgit/actions/runs/46212930937)

**After:** The new worktree contained A’s tracked bytes, not B’s, and did not contain the untracked file. The JSON receipt named A and its Git tree, with a separate managed fork base. The source HEAD, index entries, and local file contents matched their values before the command. [Frozen Git commit worktree e2e, run 46214314924](https://github.com/hyper-swe/mgit/actions/runs/46214314924/job/141194812936)

The [CLI scenario](../../scripts/e2e/exact_git_commit.py) checks a successful start. It does not simulate a crash or a competing publication.
