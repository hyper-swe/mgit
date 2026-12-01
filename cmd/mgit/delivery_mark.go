package main

import (
	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/store/index"
)

// shownCommit is `show <hash> --json`: the commit, and its delivery label when
// the ledger has a row for it. Refs: MGIT-323.6
type shownCommit struct {
	*model.Commit
	Delivery index.Delivery `json:"delivery,omitempty"`
}

// deliveryMark ends a ledger row's text line. A delivered row carries no mark.
// Refs: MGIT-323.6
func deliveryMark(delivery index.Delivery) string {
	switch delivery {
	case index.DeliveryUndelivered:
		return " [undelivered]"
	case index.DeliveryUnknown:
		return " [delivery unknown]"
	default:
		return ""
	}
}
