# MGIT-11.12.8: verify recomputes the content hash

A user runs `mgit verify` to learn whether the records of a task are as they were written. It checks that each commit exists and recomputes each record's content_hash from the diffs stored with it.

- An altered hash, or a record that has lost its stored diffs, fails the command.
- A record that names a formula this build does not know fails, and a bundle holding one is refused whole.
- A record with no stored diffs, such as one imported from a bundle, is listed as not checked. The command succeeds when nothing fails, and it prints how many records were verified and how many were not. It prints "All checks passed" only when every record is verified.
