# FEAT-3.347.1.8.1: an existing host key is loaded and not replaced

**Situation.** The sandbox daemon builds its attestation service more than once per start, and the loader generates a key
only when none can be loaded. Nothing pinned that second half: a loader that generated a fresh key on every call passed the
whole package, and would have made every attestation signed before it unverifiable.

**Behaviour now.** Unchanged. A host root that already has a signing key keeps it: calling the loader again leaves the key
file byte for byte as the first call wrote it.

**Test.** `TestLoadOrGenerateAttestor_ExistingKeyIsNotReplaced` (in `cmd/mgit-sandboxd`) loads the attestor twice on one new
host root and compares the key file bytes after each call. With the loader changed to always generate, it fails with "the
second call replaced the existing key".

**Does not change.** Key generation on a host root that has none (FEAT-3.347.1.8), key permissions, and which backends can
run a review.
