# MGIT-348: the 0.8.2 changelog and release notes

## Before

The changelog had no section for 0.8.0 or 0.8.2, and one entry that shipped in
v0.8.0 was still under Unreleased. The published release notes are the header
from the release configuration followed by a list of commit subjects.

With the tests alone (commit `17e630e`, run `46717464157`, `Test` job) the
three tests below failed.

## After

1. For the tag v0.8.2 the release body opens with "This release contains
   security fixes. We recommend that all users upgrade.", followed by the usual
   header, with no commit list. A later tag keeps the list and does not carry
   the sentence. — `TestReleaseNotes_V082OpensWithTheSentenceAndHasNoCommitList`
2. The whole v0.8.2 body can be read before the tag in
   `internal/packaging/testdata/release-body-v0.8.2.md`, and the release
   configuration renders to exactly that. —
   `TestReleaseNotes_V082BodyIsTheFileThatCanBeReadBeforeTheTag`
3. The 0.8.2 section holds the `linux_arm64` statement and that sentence, the entry that shipped in v0.8.0 is
   under 0.8.0, and it is no longer under Unreleased. —
   `TestReleaseNotes_ChangelogSectionsForV080AndV082`

With the change (commit `02f2bef`, run `46719557959`) the three tests passed,
and so did the `linux_arm64` statement check.

4. The recorded guest base is the image `debian:12` named when the release was
   prepared, and the container test leg pins the same digest. —
   `TestGuestBase_TheContainerLegPinsTheDigestTheRecordNames`

## Not shown

A release rehearsal builds in snapshot mode, which skips the generated commit
list. The test renders the header with Go templates over the tag; it does not
run the release tool, so the published body is still worth reading after the
tag.
