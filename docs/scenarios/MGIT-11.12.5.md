# content_hash covers the agent and records its formula

1. In an initialized repository, run `mgit commit -a --task-id T-1 -m "first"`,
   then `mgit show --json <commit>`. The output carries `content_hash` and
   `content_hash_version: 2`.
2. Two records that differ only in `agent_id` have different content_hash
   values.
3. Open a repository whose index was written by an earlier release. Its records
   keep their content_hash values and carry no `content_hash_version`; they
   recompute with the original formula.
4. `session_id`, `commit_type`, `branch` and sub-second time are not covered
   (ADR-002).
