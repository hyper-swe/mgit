# FEAT-3.347.1.8: the first daemon on a new host root serves review

**Situation.** On a new host root, `mgit sandbox review prepare` was refused with "no review service is wired" until the
sandbox daemon had been stopped and started again. The daemon set up the review service before the step that creates the
host key the service signs with.

**Behaviour now.** The daemon creates the key, if the host root has none, before it sets up review. The first daemon
answers `review prepare`. An existing key is loaded and not replaced. If no key can be loaded or created, review stays
unserved and the daemon log says why; nothing is signed without a key.

**Test.** `TestRun_FirstDaemonOnANewHostRoot_ServesReviewPrepare` (Linux) starts the daemon on a new host root, sends a
`review prepare` that names a map nobody installed, and expects the review service's own `MAPPING_MISMATCH` refusal with
`reviewer_started=false`. It also checks that the private key is owner-only.

**Does not change.** Which backends can run a review.
