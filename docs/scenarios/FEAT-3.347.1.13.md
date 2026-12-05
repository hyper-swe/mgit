# FEAT-3.347.1.13: the libkrun reviewer runs with the daemon user's ids

**Situation.** A review guest on libkrun shares the composed base from the host. The daemon does not run as root and
changes no ownership, so the guest sees the daemon user as the owner of every file, and the base carries no permission
for other users. The daemon left the reviewer at the default unprivileged id, 65534, which could not enter the base: the
entrypoint failed with "permission denied".

**Behaviour now.** On the libkrun backend the daemon configures the reviewer with the uid and gid of its own user, and the
group that may read the credential file in the guest is the same group. The reviewer is still an ordinary user in the
guest. Sharing the owner's numeric id gives it nothing to write with: what protects the base is that the host side of the
share is read-only, for guest root too. Id 0 is never configured. A daemon that runs as root leaves the reviewer at 65534
and says so in its log when it starts, and a user whose group is 0 keeps the default group. Every other backend keeps the
default ids.

**Test.** `TestReviewRunnerConfig_ReviewerIdentity` (in `cmd/mgit-sandboxd`) builds the runner configuration the daemon
builds, for each backend and for ordinary, root and id-less hosts, and reads the reviewer ids and the credential group.
`TestReviewRunnerConfig_ARootDaemonSaysTheReviewerCannotOwnTheBase` reads the log line.

**Shown failing first**, with the configuration moved into one function and its behaviour unchanged (360fa5d):
[test (linux/arm64)](https://github.com/hyper-swe/mgit/actions/runs/47549161140/job/145764625734) and
[release-shaped workspace](https://github.com/hyper-swe/mgit/actions/runs/47549161140/job/145764625926).

**Not shown here.** No guest boots in these tests. The review run still admits only the `kvm` backend, so a libkrun
review is not served until that is changed, which is separate work. A review in a real libkrun guest with these ids is to
be shown on a Linux machine.

**Does not change.** The composed base and its file modes, task guests, and the `kvm` review path. A copy of the base made
readable for a distinct reviewer id, used only by review guests, is a possible later hardening.
