package index

import (
	"context"
	"database/sql"
	"fmt"
)

// Delivery says what the local ledger knows about one row reaching the host.
// It is a label for readers. It authorizes nothing: content readers use
// GetContentCommits and RequireContentCommit. Refs: MGIT-323.6
type Delivery string

// The three delivery labels. Refs: MGIT-323.6
const (
	DeliveryDelivered   Delivery = "delivered"
	DeliveryUndelivered Delivery = "undelivered"
	// DeliveryUnknown is a row with no usable local event: one written before
	// delivery was recorded, or one imported from a bundle.
	DeliveryUnknown Delivery = "unknown"
)

// Delivery labels one row by the same rule the content boundary applies.
func (r ContentRecord) Delivery() Delivery {
	switch {
	case RequireKnownContentOrigins([]ContentRecord{r}) != nil:
		return DeliveryUnknown
	case r.State == AdmissionDelivered:
		return DeliveryDelivered
	default:
		return DeliveryUndelivered
	}
}

// LabeledCommit is a ledger row with its delivery label, as readers print it.
type LabeledCommit struct {
	CommitRecord
	Delivery Delivery `json:"delivery,omitempty"`
}

// GetLabeledTaskCommits returns every ledger row of a task, in position order,
// each with its label. Rows and events are read in one transaction.
// Refs: FR-4, MGIT-323.6
func (s *Store) GetLabeledTaskCommits(ctx context.Context, taskID string) ([]LabeledCommit, error) {
	snapshot, err := s.GetContentSnapshot(ctx, taskID)
	if err != nil {
		return nil, err
	}
	var rows []LabeledCommit
	for _, r := range snapshot {
		rows = append(rows, LabeledCommit{CommitRecord: r.CommitRecord, Delivery: r.Delivery()})
	}
	return rows, nil
}

// CommitDelivery labels a commit hash from all its ledger rows, and returns ""
// for a hash with none. Rows that disagree give the label that claims least:
// unknown, then undelivered. Refs: MGIT-323.6
func (s *Store) CommitDelivery(ctx context.Context, hash string) (Delivery, error) {
	var label Delivery
	err := s.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := readContentSnapshot(ctx, tx, " WHERE t.commit_hash = ? ORDER BY t.id", hash)
		if err != nil {
			return err
		}
		for _, r := range rows {
			next := r.Delivery()
			if label == "" || next == DeliveryUnknown || (next == DeliveryUndelivered && label == DeliveryDelivered) {
				label = next
			}
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("delivery of commit %s: %w", hash, err)
	}
	return label, nil
}
