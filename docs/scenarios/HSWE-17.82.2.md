# HSWE-17.82.2: rollback --commit returns the task to that step

## What happens

1. A task records three steps: step one adds `a.txt` and `b.txt`, step two rewrites `a.txt`, step three adds `c.txt`.
2. `mgit rollback --commit <step one> --dry-run` lists the two steps it would undo and the files it would change: `modified: a.txt` and `deleted: c.txt`. Nothing changes.
3. `mgit rollback --commit <step one>` creates one revert commit. `a.txt` holds its step-one content, `b.txt` stays, and `c.txt` is removed. Steps two and three stay in history.
4. `mgit rollback --commit <step three>`, the task's latest step, is refused: nothing follows it. The refusal says to roll back with the task ID and no hash to undo every step. A squash of the task does not change this: the squash artifact sits on `task/<ID>`, not in the branch's history, so it is not a step that follows.
5. A step of the task made on another branch is refused when it is not in the current branch's history: the task's history here does not pass through it, so there is no point to return to. Nothing changes.

Before this change, `--commit`, `--to-commit` and a positional hash used the hash only to find the task, and the revert undid every step of it, step one included. A text dry run printed one line and no files.

## The rule

A hash returns the task to that step, as the requirements define it: the task's later steps are undone, and the step and the ones before it stay in effect. `--task-id` without a hash still undoes the whole task. The revert is a new commit; no step is deleted. The same conflict checks apply: a path another task changed, or one with uncommitted local changes, is refused.

## Tests

- `TestRollbackTask_ToCommit_UndoesOnlyLaterSteps`, `TestRollbackTask_ToLatestCommit_NothingToUndo` and `TestRollbackTask_ToCommit_DryRun_NoChanges`, `TestRollbackTask_ToCommit_OffHistoryTarget_Refused` and `TestRollbackTask_ToLatestCommit_AfterSquash_RefusedAsLatest` in `internal/service/rollback_to_commit_test.go`.
- `TestRollbackCLI_ToCommit_DryRunListsStepsAndFiles` in `cmd/mgit/rollback_to_commit_test.go` drives the command.
