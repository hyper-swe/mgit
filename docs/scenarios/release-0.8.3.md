# The 0.8.3 changelog and release notes

## Before

The changes since v0.8.2 were under Unreleased, review runs on the Linux libkrun
backend had no entry, and the release configuration still described v0.8.2.

With the tests alone (commit `340cd07`, run `48145857625`) the three tests below
are the ones expected to fail.

## After

The tests and the file named in items 1 and 2 are those of the tag v0.8.3. They
now check the text of the newest release, under names that say so.

1. For the tag v0.8.3 the release body opens with two sentences about this
   release, followed by the usual header, with no commit list. A later tag keeps
   the list and does not carry them. —
   `TestReleaseNotes_V083OpensWithItsSummaryAndHasNoCommitList`
2. The whole v0.8.3 body can be read before the tag in
   `internal/packaging/testdata/release-body-v0.8.3.md`, and the release
   configuration renders to exactly that. —
   `TestReleaseNotes_V083BodyIsTheFileThatCanBeReadBeforeTheTag`
3. The 0.8.3 section is dated, opens with the `linux_arm64` statement and holds
   the changes since v0.8.2. — `TestReleaseNotes_ChangelogSectionForV083`

## Not shown

The tests render the header with Go templates over the tag; they do not run the
release tool, so the published body is still worth reading after the tag.
