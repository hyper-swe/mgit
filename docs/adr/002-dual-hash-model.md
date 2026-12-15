# ADR-002: Dual-Hash Model (SHA-1 + SHA-256)

**Status:** Accepted
**Date:** 2026-03-09
**Refs:** NFR-5.1, NFR-5.1a, FR-3.1, FR-12.3

---

## Context

mgit's specification originally stated "SHA-256 for all commit identifiers" (NFR-5.1). However, go-git v5 — the embedded git engine selected in ADR-001 — uses **SHA-1** for git object IDs. This is inherent to the git object format. SHA-256 support in git itself is experimental (introduced in git 2.29, opt-in, and not interoperable with SHA-1 repositories). go-git v5 does not support SHA-256 object IDs in production.

This creates a conflict: the specification mandates SHA-256, but the underlying engine mandates SHA-1.

## Decision

mgit adopts a **dual-hash model**:

| Hash | Algorithm | Purpose | Source |
|------|-----------|---------|--------|
| Git object ID | SHA-1 | Structural addressing within go-git object store | go-git native (unavoidable) |
| `content_hash` | SHA-256 | mgit integrity verification, tamper detection | mgit application layer |

### How it works

1. **Git object IDs (SHA-1)** are used for all go-git operations: object lookup, reference pointers, parent chain navigation, tree addressing. These are produced by go-git and cannot be changed without forking the library.

2. **Content hash (SHA-256)** is a separate field in the mgit commit data model (FR-3.1), stored in the `task_commits` SQLite index alongside the git SHA-1 object ID, together with the version of the formula that produced it (see "Content hash formulas").

3. **Integrity verification** recomputes both at the sandbox land boundary (FR-17.5):
   - SHA-1: recompute from git object content, compare to the claimed object ID
   - SHA-256: recompute from mgit metadata, compare to the claimed content_hash

   `mgit verify` recomputes the stored content_hash of each record that was written with its hashed diffs (see "What verify recomputes").

4. **Audit trail references** use SHA-256 content_hash as the canonical identifier for regulatory compliance (DO-178C, IEC 62304). Git SHA-1 object IDs are treated as internal implementation details.

## Content hash formulas

Revised 2026-12-14 (MGIT-11.12.5). Every record names its formula in `content_hash_version`, and is recomputed with that formula only. No existing record is rewritten.

| Version | Input to SHA-256 | Used for |
|---|---|---|
| 0 (no stored version) | `message`, `file_diffs` as JSON, `task_id`, parent commit SHA-1, `created_at`, concatenated | records written before this revision |
| 2 | the tag `mgit.content_hash.v2`, then `message`, `file_diffs` as JSON, `task_id`, parent commit SHA-1, `created_at`, `agent_id`, each preceded by its length as 8 bytes, big-endian | every new record |

`created_at` is UTC to the second. The parent is identified by its git commit ID, not by its content_hash.

**Not covered by any version:** sub-second time, `session_id`, `commit_type` and `branch`. A stored git commit does not hold them, so a hash that included them could not be recomputed. Two records that differ only in those fields have the same content_hash.

A new landing must use the current version. A version this build does not know never matches.

An mgit release older than this revision can open the upgraded index, and the rows it writes are recorded as version 0. It cannot import a bundle that carries version 2 rows: the bundle checksum does not match.

## What verify recomputes

Added by MGIT-11.12.8. Each new record stores the exact `file_diffs` bytes its hash covered. `mgit verify` rebuilds `message`, parent, `created_at` and `agent_id` from the git object, takes `task_id` from the record and the diffs from the store, and compares. A difference, a record that has lost its stored diffs, or a version this build does not know fails the command.

A record written before this, or imported from a bundle, holds no diffs. It is reported as not checked, never as verified; bundles do not carry the diffs.

**What the hash covers per path.** For commits made with the CLI or the MCP server the hashed `file_diffs` is `null`, so content_hash does not cover file content there: the content of those commits rests on the git tree's SHA-1. A squash hashes an empty list: it takes its diffs from the records it joins, and commits read back from git carry none, so its content likewise rests on the tree's SHA-1 (tracked as MGIT-11.12.11). Sandbox landings hash the paths and blob ids that changed. Rollback and cherry-pick hash the diffs they applied, and the REST API hashes the diffs the caller sent.

**Limits.** The check finds a stored hash that no longer matches its record. It does not stop someone who can write the database from rewriting the hash and the diffs together, and it does not compare the record's `agent_id` with the object. An imported record may name version 0, which does not cover `agent_id`.

`task_commits` refuses updates in the database itself.

## Rationale

### Why not wait for SHA-256 in go-git?

- SHA-256 support in git is experimental and opt-in (not default)
- go-git has no timeline for SHA-256 object ID support
- Changing git hash algorithms requires repository migration — a breaking change
- Blocking mgit on this feature would delay development indefinitely

### Why not fork go-git to add SHA-256?

- Forking a critical dependency creates long-term maintenance burden
- go-git is a complex library (~50K lines); a fork would drift quickly
- The dual-hash model achieves SHA-256 integrity without modifying go-git

### Why not use SHA-256 exclusively (custom store)?

- ADR-001 chose go-git specifically for its mature git compatibility
- A custom store would lose git protocol interoperability
- The `--to-git` export feature requires standard git objects

### Is SHA-1 a security risk?

SHA-1 collision attacks (SHAttered, 2017) are a known concern. However:
- Git uses a hardened SHA-1 variant that detects known collision patterns
- mgit's content_hash (SHA-256) provides the cryptographic guarantee
- If a SHA-1 collision is detected, mgit's SHA-256 content_hash will diverge, and `mgit verify` will flag the inconsistency
- The dual-hash model is strictly stronger than SHA-1 alone

## Consequences

### Positive
- SHA-256 integrity guarantee without go-git modification
- Full git protocol compatibility maintained
- `mgit verify` can detect both git-level and mgit-level tampering
- Clear separation of concerns: git handles storage, mgit handles integrity

### Negative
- Two hash computations per commit (negligible performance cost)
- Developers must understand the distinction between the two hash fields
- Commit data model has both `commit_id` (SHA-1) and `content_hash` (SHA-256) fields

### Implementation Notes

```go
// In model/commit.go — both hashes present
type Commit struct {
    CommitID    string    // SHA-1 from go-git (git object ID)
    ContentHash string    // SHA-256 from mgit (integrity hash)
    // ... other fields
}

// In store/git/commit.go — compute content hash after go-git creates commit
func (s *GitStore) CreateCommit(ctx context.Context, ...) (*model.Commit, error) {
    // go-git produces SHA-1 commit ID
    gitCommitHash, err := s.repo.CreateCommit(...)

    // mgit computes SHA-256 content hash (internal/model/content_hash.go)
    c.CommitID = gitCommitHash.String()
    c.ContentHashVersion = model.ContentHashV2
    c.ContentHash = c.ComputeContentHash()
    return c, nil
}
```

---

**Supersedes:** Original NFR-5.1 ("SHA-256 for all commit identifiers")
**Updated by:** NFR-5.1 (revised), NFR-5.1a (new)
