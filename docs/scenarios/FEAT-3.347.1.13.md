# FEAT-3.347.1.13: the libkrun reviewer is its own user and can enter the composed base

**Situation.** A review guest on libkrun shares the composed base from the host. The daemon does not run as root, so the
guest sees the daemon user as the owner of every file, and the base carries no permission for the group or for other
users. The daemon left the reviewer at the default unprivileged id, 65534, which could not enter the base: the
entrypoint failed with "permission denied".

**Behaviour now.** On the libkrun backend the daemon configures the reviewer with a user id of its own, 64999, and the
group of the daemon; the group that may read the credential file in the guest is the same group. The reviewer owns
nothing it reads. Before a review launch the host gives the daemon's group read access to the composed base, and search
on its directories and programs, including a base composed earlier. It adds no write permission and no permission for
other users, follows no link, and leaves the base's content digest as it was. A base whose user list already has id
64999, or whose user list is not a plain file, is refused and left unchanged. A daemon that runs as root, with the root
group, or already under id 64999 keeps the default id, which cannot enter the base, and says why in its log. Every other
backend keeps the default ids, and a task guest changes nothing on its base.

**Test.** `TestReviewRunnerConfig_ReviewerIdentity` and `TestReviewRunnerConfig_SaysWhyTheReviewerCannotEnterTheBase`
(`cmd/mgit-sandboxd`) read the configured ids, the credential group and the log line.
`TestGrantReviewerAccess_*` (`internal/sandboxd/basecache`) build an owner-only base and read every mode and group, a
file outside the base behind a link, the digest, and the refusals.
`TestCreateVM_AReviewLaunchGrantsTheDaemonGroupTheBase` (`internal/sandboxd/backend/libkrun`) reads the base mode after a
review launch and after an ordinary one.

**Shown failing first:** CI run 47639428503 at 890ec40, the test commit alone: `TestReviewRunnerConfig_ReviewerIdentity` (three cases), `TestReviewRunnerConfig_SaysWhyTheReviewerCannotEnterTheBase` and `TestCreateVM_AReviewLaunchGrantsTheDaemonGroupTheBase` fail on the code before the fix.

**Not shown here.** No guest boots in these tests. The review run still admits only the `kvm` backend, so a libkrun
review is not served until that is changed, which is separate work. The review's own files need group permission too,
which is separate work. Still to be shown in a real libkrun guest on Linux: that the reviewer cannot write the base or
the review's files, and that the seal holds.

**Note for an operator.** With `MGIT_BASE_CACHE` pointed at a directory other users can reach, members of the daemon's
group can read a base after a review launch. The default cache sits under a directory only its owner can enter.

**Grant refused.** A review launch whose base the grant refuses releases the staging directory, so teardown can remove it. `TestCreateVM_AReviewLaunchTheGrantRefusesReleasesTheStage` failed first in CI run 47641922298 at 58955b0 (tests alone).
