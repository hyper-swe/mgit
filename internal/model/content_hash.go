package model

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash"
)

// Content hash formulas (ADR-002). A record stores which one produced its
// content_hash so it is always recomputed with that formula.
const (
	// ContentHashLegacy is the first formula, and what a record with no stored version means.
	ContentHashLegacy = 0
	// ContentHashV2 length-prefixes each field and covers agent_id.
	ContentHashV2 = 2
)

// contentHashV2Tag separates this formula's input from any other.
const contentHashV2Tag = "mgit.content_hash.v2"

// contentHashTimeFormat is second precision: a stored git commit holds no more.
const contentHashTimeFormat = "2006-01-02T15:04:05Z"

// ComputeContentHash returns the mgit SHA-256 integrity hash (ADR-002) under
// the formula named by ContentHashVersion, or "" for a formula this build
// does not know. It is the single definition of content_hash, shared by
// commit creation (store/git) and sandbox land re-verification (FR-17.5,
// FR-17.24). Refs: ADR-002, FR-3.1, FR-17.24, NFR-5, MGIT-11.12.5
func (c *Commit) ComputeContentHash() string {
	return c.ContentHashWith(c.HashedFileDiffs())
}

// HashedFileDiffs returns the exact bytes content_hash covers for FileDiffs.
// They are stored with the ledger row so verify can recompute. Refs: MGIT-11.12.8
func (c *Commit) HashedFileDiffs() []byte {
	diffsJSON, _ := json.Marshal(c.FileDiffs) //nolint:errcheck // marshal of known type
	return diffsJSON
}

// KnownContentHashVersion reports whether this build has the formula.
func KnownContentHashVersion(v int) bool {
	return v == ContentHashLegacy || v == ContentHashV2
}

// ContentHashWith is ComputeContentHash over stored diff bytes. The bytes are
// used as they are: decoding and encoding them again need not give them back.
// Refs: ADR-002, MGIT-11.12.8
func (c *Commit) ContentHashWith(diffsJSON []byte) string {
	fields := [][]byte{
		[]byte(c.Message),
		diffsJSON,
		[]byte(c.TaskID.String()),
		[]byte(c.ParentID),
		[]byte(c.CreatedAt.UTC().Format(contentHashTimeFormat)),
	}
	h := sha256.New()
	switch c.ContentHashVersion {
	case ContentHashLegacy:
		for _, f := range fields {
			h.Write(f)
		}
	case ContentHashV2:
		h.Write([]byte(contentHashV2Tag))
		for _, f := range append(fields, []byte(c.AgentID)) {
			writeLengthPrefixed(h, f)
		}
	default:
		return ""
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// writeLengthPrefixed writes a field after its 8-byte big-endian length, so
// no byte can move from one field to the next without changing the digest.
func writeLengthPrefixed(h hash.Hash, field []byte) {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(len(field)))
	h.Write(n[:])
	h.Write(field)
}
