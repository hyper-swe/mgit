# The seal's exec error is named in the review refusal

Scenario: `review-seal-exec-error-surfaced`.

Provision a review guest whose manager fails the seal exec before the seal
runs (a transport or launch error, such as the host worktree sync refusing).
The refusal still reads "the lease could not be sealed in the guest" and now
carries the manager's error after it, clipped to 300 characters, as a seal's
own stderr already was. The guest is still removed and the refusal code is
unchanged. A seal that runs and exits non-zero keeps its stderr as before.
