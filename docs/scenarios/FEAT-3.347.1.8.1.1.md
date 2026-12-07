# FEAT-3.347.1.8.1.1: the attestor the loader returns signs with the stored key

**Situation.** FEAT-3.347.1.8.1 pins that the key file on a host root is left alone when the loader runs again. It does not
pin the key the returned attestor signs with. A loader that left the file alone but returned a service over a fresh,
unstored key passed the whole package, and the daemon would sign with a key nothing could check after a restart.

**Behaviour now.** Unchanged. The attestor the loader returns holds the stored key, whether the call generated that key or
found it already there: what it signs, a service built from the key file on the same host root verifies, and the other way
round, under one key id.

**Test.** `TestLoadOrGenerateAttestor_ReturnedAttestorSignsWithTheStoredKey` (in `cmd/mgit-sandboxd`) loads the attestor
on a new host root (which generates the key), builds a second service straight from the stored key file, then loads the
attestor again (which finds the key). Each loaded attestor and the stored-key service sign a subject and verify the
other's. A loader that signs with any key other than the stored one, a fresh unstored key or one kept only in the
process's memory, fails the cross-verification.

**Does not change.** The key file itself (FEAT-3.347.1.8.1), key generation on a host root that has none, and which
backends can run a review.
