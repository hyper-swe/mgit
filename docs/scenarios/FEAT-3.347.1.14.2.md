# Checking a review manager's declaration

The Linux daemon should report read-only copy support for a configured review manager with an eligible reviewer identity. A declaration alone does not confirm delivery for a particular guest.

The tagged Linux daemon test failed at commit 80891ebe in CI run 47693585309: the eligible case reported an empty declaration. No failure was printed for the three ineligible identities. The test does not start a guest.
