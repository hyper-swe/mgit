# Verify a host-sealed review lease

On Linux, a read-only copy must contain only the attestation and its evidence.
The reviewer reads through its group without owning either file. A writable
delivery, an unexpected owner or mode, or evidence with the wrong digest must
stop review before the reviewer starts.

The first Linux regression test at d09859f received a command-line usage
error instead of checking the declared delivery. The correction distinguishes
a launch image from a read-only copy. A launch image retains its existing
seal. For a copy, the host stages files with mode 0440 in a 0550 directory;
the guest checks their digest, shape, permissions and ownership and accepts
only a read-only-filesystem result from an exclusive create probe.

This does not enable a new backend. An end-to-end run with the real delivery
is a separate requirement; simulated read-only errors are not that proof.

## A changed copy is refused on its digest

A read-only copy whose evidence changed after the host sealed it is refused
on the evidence digest, before its shape, owner or read-only state are
checked, and the guest changes nothing. The test
`TestReviewSeal_ReadonlyCopyRefusesChangedEvidenceOnTheDigest` holds this for
the read-only delivery; the earlier digest test ran only the launch-image
delivery.
