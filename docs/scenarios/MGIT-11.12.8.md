# MGIT-11.12.8: verify recomputes the content hash

A user runs `mgit verify` to learn whether the records of a task are as they were written. Before this change it checked only that the commits exist, so a stored content_hash that had been altered passed.

Now:

- A record written from now on is recomputed. An altered hash, or a record that has lost its stored diffs, fails the command.
- A record that names a formula this build does not know fails, and a bundle holding one is refused whole.
- A record written earlier, or imported from a bundle, is listed as not checked. The command still succeeds when nothing fails, and it prints how many were verified and how many were not, never "All checks passed".

Bundles do not carry the diffs yet (MGIT-11.12.10).
