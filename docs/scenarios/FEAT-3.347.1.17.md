# Finding the 0.8.2 release notes

A reader looking for changes in 0.8.2 previously found the three pending entries under Unreleased, with no dated section for that version. The changelog now groups those entries under 0.8.2 (2026-12-06) and leaves Unreleased empty for future changes.

To check, compare the changelog with the base revision: removing only the new version heading, the platform note that follows it (the same words every release carries, which a packaging test requires of the newest release) and the blank lines around them restores the original file byte for byte. This documentation change does not create a tag or publish a release.
