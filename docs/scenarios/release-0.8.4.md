# The 0.8.4 changelog and release notes

The tests and the file named in items 1 and 2 are those of the tag v0.8.4. They
now check the text of the newest release, under names that say so.

1. For the tag v0.8.4 the release body opens with one sentence of summary and
   the advice to upgrade, followed by the usual header, with no commit list. A
   later tag keeps the list and does not carry them. —
   `TestReleaseNotes_V084OpensWithItsSummaryAndHasNoCommitList`
2. The whole v0.8.4 body can be read before the tag in
   `internal/packaging/testdata/release-body-v0.8.4.md`, and the release
   configuration renders to exactly that. —
   `TestReleaseNotes_V084BodyIsTheFileThatCanBeReadBeforeTheTag`
3. The 0.8.4 section is dated, opens with the `linux_arm64` statement and the
   summary, and lists two changes. — `TestReleaseNotes_ChangelogSectionForV084`
4. A push to a `release/` branch runs the CI and e2e workflows, as a push to
   main does. — `TestWorkflows_PullRequestsAreCheckedAgainstEveryBase`
