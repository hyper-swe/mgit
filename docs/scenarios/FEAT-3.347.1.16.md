# FEAT-3.347.1.16: the grant to the reviewer keeps a file's set-id and sticky bits, and a test says so

**Situation.** Before a libkrun review launch the host gives the daemon's group read access to the composed base (see
FEAT-3.347.1.13). The grant keeps a file's setuid, setgid and sticky bits. The question raised in review was whether the
reviewer, a user of its own in that group, could run a set-id file the daemon owns and gain its identity in the guest.

**Decision.** Keep the bits. The reviewer is launched with no_new_privs set and no capabilities, so running a set-id file
gives it no new identity; the launch tests read `NoNewPrivs: 1` and an empty effective capability set
(`internal/reviewlaunch`). The composed base is cached per image and shared by every other launch of that image, which
still needs those bits to work; dropping them in the grant would change what every sandbox on that base can run, for a
risk the launch already closes. The shares are read-only too, so a set-id file cannot be replaced or written through them.

**What is pinned.** `TestGrantReviewerAccess_KeepsTheSetIDAndStickyBits` (`internal/sandboxd/basecache`) builds an
owner-only base with a setuid file, a setgid file and a sticky directory, grants, and reads each mode back: group read
and search added, the set-id and sticky bits still there. A change that drops them fails that test.

**Shown failing first:** this change adds a test of behaviour that already holds, so there is no red run on the old code.
Delete-the-subject: not yet run.

**Not covered.** No guest run: the test reads modes on the host. Whether the reviewer's launch really sets no_new_privs in
a guest is the launch tests' claim, not this change's.
