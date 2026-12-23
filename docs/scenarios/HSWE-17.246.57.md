# HSWE-17.246.57: `mgit gc` keeps every recorded commit

**Situation.** A task's records name commits, and some of them are on no branch. The user runs `mgit gc`.

**Behaviour.** Before it packs, `mgit gc` looks for commits that the task records name and no branch leads to. It writes a
ref under `refs/mgit-kept` for them, one for each line of commits, and says how many it wrote. The commits and their
files stay readable, and `mgit squash` still finds them.

A recorded commit can be incomplete in the store, when some of its files or earlier commits are missing, or when it holds
a link. `mgit gc` then packs, deletes no old pack, and says how many such commits there are. A record whose commit is not
in the store, as after `mgit import`, is passed over.

With `--json` the two numbers are `kept_refs` and `incomplete_commits`.

**Tests.** `TestGC_KeepsEveryRecordedCommit` (`cmd/mgit`) runs `mgit gc` and then reads a file
from every recorded commit. `TestGCService_Run_KeepsRecordedCommitsWithOneRefForALine`,
`TestGCService_Run_IncompleteRecordedCommit_KeepsTheOldPacks` and `TestGCService_Run_RecordWithoutItsCommit_IsPassedOver`
(`internal/service`) hold the rest.
