# MGIT-330: rollback after an in-place init keeps the files that were there

## Situation

A developer has a committed repository. They run `mgit init`, edit one file,
run `mgit commit -a --task-id <id>`, then `mgit rollback --task-id <id>`.

## Expected

The rollback undoes the edit. Every other file stays with its content,
including an uncommitted edit, an untracked file and an ignored file that
were there before `mgit init`.

## What this guards

`mgit init` records the files already in the directory as the base, so the
first task contains only its own changes. The test runs the sequence with no
`mgit status` in between, because `status` can record a base itself.

## Test

`TestRollbackFirstTaskAfterInitKeepsExistingFiles` in `cmd/mgit`.

## Runs (2026-11-30, Linux, Go from go.mod)

- Passes, all three cases: committed files only, with an uncommitted edit,
  with an untracked file.
- With the base step removed from `Init`, all three fail: existing files are
  no longer there after the rollback.
- `go test -p 2 ./...`: 69 packages `ok`, none failed.
