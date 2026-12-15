package index

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"fmt"
	"io"
)

// HashRow is a ledger row with what verify needs to recompute its hash.
type HashRow struct {
	CommitRecord
	// HasDiffs says the row was written with its diffs.
	HasDiffs bool
	// Packed is the stored form; nil when there is none. See UnpackDiffs.
	Packed []byte
}

// packDiffs compresses the hashed diff bytes; nil stays NULL.
func packDiffs(diffs []byte) (any, error) {
	if diffs == nil {
		return nil, nil
	}
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := w.Write(diffs); err != nil {
		return nil, fmt.Errorf("compress diffs: %w", err)
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("compress diffs: %w", err)
	}
	return b.Bytes(), nil
}

// UnpackDiffs returns the hashed diff bytes of a stored value.
func UnpackDiffs(packed []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return nil, fmt.Errorf("read stored diffs: %w", err)
	}
	diffs, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read stored diffs: %w", err)
	}
	return diffs, nil
}

// GetHashRows returns the rows of a task, or every row when taskID is empty.
// Refs: MGIT-11.12.8
func (s *Store) GetHashRows(ctx context.Context, taskID string) ([]HashRow, error) {
	const querySQL = `SELECT task_id, commit_hash, content_hash, content_hash_version, agent_id,
		has_hashed_diffs, hashed_diffs
		FROM task_commits WHERE ? = '' OR task_id = ? ORDER BY id ASC`

	var out []HashRow
	err := s.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, querySQL, taskID, taskID)
		if err != nil {
			return fmt.Errorf("query hash rows: %w", err)
		}
		defer rows.Close() //nolint:errcheck // rows.Close error is non-critical after successful read
		for rows.Next() {
			var r HashRow
			if err := rows.Scan(&r.TaskID, &r.CommitHash, &r.ContentHash, &r.ContentHashVersion,
				&r.AgentID, &r.HasDiffs, &r.Packed); err != nil {
				return fmt.Errorf("scan hash row: %w", err)
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}
