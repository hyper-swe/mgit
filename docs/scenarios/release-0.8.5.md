# The 0.8.5 changelog and release notes

1. For the tag v0.8.5 the release body opens with the summary, the steps for
   users of isolated reviews and the changed meaning of `mgit rollback` with a
   commit hash, followed by the usual header, with no commit list.
   A later tag keeps the list and does not carry them. —
   `TestReleaseNotes_V085OpensWithItsSummaryAndHasNoCommitList`
2. The whole v0.8.5 body can be read before the tag in
   `internal/packaging/testdata/release-body-v0.8.5.md`, and the release
   configuration renders to exactly that. —
   `TestReleaseNotes_V085BodyIsTheFileThatCanBeReadBeforeTheTag`
3. The 0.8.5 section is dated, opens with the `linux_arm64` statement and the
   summary, and lists three changes and ten fixes. The changed meaning of
   `mgit rollback` with a commit hash comes first. —
   `TestReleaseNotes_ChangelogSectionForV085`
