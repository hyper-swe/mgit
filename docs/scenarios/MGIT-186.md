# MGIT-186: what a refused sandbox sync tells you

## What happens

1. A user syncs a worktree into a running sandbox.
2. mgit reads the guest's tree back and finds that a planned path is not as staged, so it refuses to report the sync.

Before this change the message ended by saying that, if the sync failed the same way again, the guest's tree was not the one being written to. That is one possible cause among several, and it once sent a reader to check paths when the guest held a file where a link had been staged. Now the message still names each path and how it is wrong, and lists only the causes that those kinds of mismatch leave open:

- absent or still present: the tree written may not be the tree the guest mounts, or the guest removed or recreated the path during the apply;
- stale content: the staged entry and the guest's may be different kinds, such as a link and a file, or the guest rewrote the file during the apply;
- mode: the destination's umask or filesystem may have dropped mode bits.

## How it is checked

Tests call the delivery check with a staged and a read-back list of files for each kind, for two kinds together, and for a link read back as a file. Each checks that the causes of the kinds found are named and the others are not. They do not run a guest.
