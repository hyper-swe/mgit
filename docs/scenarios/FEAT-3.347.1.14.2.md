# Checking a review manager's declaration

The Linux daemon should report read-only copy support for a configured review manager with an eligible reviewer identity. A declaration alone does not confirm delivery for a particular guest.

The tagged Linux daemon test failed at commit 80891ebe in CI run 47693585309: the eligible case reported an empty declaration. No failure was printed for the three ineligible identities. The test does not start a guest.

The [tagged Linux check](https://github.com/hyper-swe/mgit/actions/runs/47706776634/job/146263007465) passed at commit 62d7377. This verifies the declaration, not delivery to a running guest.

Before launch-result reporting, the confirmed-copy case failed at ecd7584 in CI run 47737073760: the launch returned an empty delivery. The regression uses a test VM; it is not a live guest receipt.
