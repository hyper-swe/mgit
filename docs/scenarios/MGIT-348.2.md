# MGIT-348.2: a new changelog entry waits under Unreleased

## Before

The changelog test for 0.8.2 required the Unreleased section to be empty. Any
change that added an entry failed it, wherever the entry was placed: run
`47869185095` fails `TestReleaseNotes_ChangelogSectionsForV080AndV082` with a
correctly placed entry.

## After

1. An entry under Unreleased, above 0.8.2, is accepted. —
   `TestReleaseNotes_ChangelogSectionsForV080AndV082`
2. The same entry placed inside 0.8.2 is refused: that section must still hold
   its two statements and exactly its two fixes. — same test
3. The entry that shipped in v0.8.0 stays under 0.8.0 and out of Unreleased. —
   same test
