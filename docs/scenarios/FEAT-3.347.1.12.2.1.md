# A review launch records no delivery baseline

## Situation

An ordinary worktree launch records what it delivered, so a later sync can
tell a host edit from a guest one. A review launch is sealed: its staged
input is never synced, so it records no baseline. No test asserted this, so
removing the review condition at launch went unnoticed.

## Test

`TestExecPreservesReviewLeaseButRefreshesOrdinaryWorktree` now checks, after
launch and before `Exec`, that the ordinary case has the baseline file and the
sealed case does not.

## Red

With the review condition removed from the launch (control commit
`efa179f`), CI run
[47830372245](https://github.com/hyper-swe/mgit/actions/runs/47830372245)
failed at the `sealed` case: "a review launch records no delivery baseline".

## Green

The product code is unchanged. The checks on the pull request head are the
receipt.
