# MGIT-115 and MGIT-184: tests that run the built command on a loaded host

## What happens

1. A test builds `mgit` and runs it as a separate process.
2. The host is busy, so a run that takes a few seconds on a quiet machine takes much longer.

Before this change the test killed the process after 10 seconds, and the failure read `mgit [init]: signal: killed`, which is how a crash looks. Now each run has two minutes, and a run the test does kill says that the test's budget was exceeded, by how long, that the harness killed it, and that it was not a crash.

## How it is checked

The tests run the test binary itself as the child, through each of the three helpers that run the built command. They check the message when the child outlives the budget, that a child that fails by itself is not blamed on the budget, and that the budget is at least two minutes.

## Not changed

Product code is unchanged. The tests that run the built command do not run in parallel with each other, as before.
