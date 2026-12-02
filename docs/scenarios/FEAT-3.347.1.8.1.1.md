# FEAT-3.347.1.8.1.1: the attestor the loader returns signs with the stored key

**Situation.** FEAT-3.347.1.8.1 pins that the key file on a host root is left alone when the loader runs again. It does not
pin the key the returned attestor signs with. A loader that left the file alone but returned a service over a fresh,
unstored key passed the whole package, and the daemon would sign with a key nothing could check after a restart.

**Behaviour now.** Unchanged. The attestor the loader returns holds the stored key: what one attestor signs, an attestor
returned by a later call on the same host root verifies, and the other way round, under one key id.

**Test.** `TestLoadOrGenerateAttestor_ReturnedAttestorSignsWithTheStoredKey` (in `cmd/mgit-sandboxd`) loads the attestor
twice on one new host root, has each sign a subject, and has the other verify it. With the load branch changed to return a
service over a fresh key made elsewhere, the cross-verification fails.

**Does not change.** The key file itself (FEAT-3.347.1.8.1), key generation on a host root that has none, and which
backends can run a review.
