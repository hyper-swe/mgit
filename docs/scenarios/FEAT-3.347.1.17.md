# Finding the 0.8.2 release notes

A reader looking for the fixes in 0.8.2 found them under Unreleased, although they ship in that version. The 0.8.2 section now lists both fixes after its `linux_arm64` statement and its release sentence, and Unreleased is empty for future changes.

Check: `TestReleaseNotes_ChangelogSectionsForV080AndV082` (`internal/packaging`) expects the two opening paragraphs word for word, then a Fixed list of exactly two entries, naming FEAT-3.347.1.13 and FEAT-6.114.5, and nothing under Unreleased. The wording of the two entries is not pinned.

With the test alone (commit `6fc6a31`, run `47759597723`) it failed in the three test jobs: "0.8.2 has no Fixed list".

With the change (commit `1775a3f`, run `47760697611`) the three test jobs passed.

This documentation change does not create a tag or publish a release. The published release notes for the tag are unchanged by it.
