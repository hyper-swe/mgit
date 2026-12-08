package index

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A commit named by several rows takes the label that claims least, in
// whatever order the rows were written. Refs: MGIT-323.6
func TestCommitDelivery_RowsThatDisagreeTakeTheLabelThatClaimsLeast(t *testing.T) {
	origins := map[string]string{"delivered": OriginHost, "undelivered": OriginLand, "unknown": ""}
	for _, c := range []struct {
		rows []string
		want Delivery
	}{
		{[]string{"unknown", "delivered"}, DeliveryUnknown},
		{[]string{"delivered", "unknown"}, DeliveryUnknown},
		{[]string{"undelivered", "delivered"}, DeliveryUndelivered},
		{[]string{"delivered", "undelivered"}, DeliveryUndelivered},
		{[]string{"unknown", "undelivered"}, DeliveryUnknown},
		{[]string{"undelivered", "unknown"}, DeliveryUnknown},
		{[]string{"delivered", "delivered"}, DeliveryDelivered},
		{nil, ""},
	} {
		t.Run(strings.Join(c.rows, ","), func(t *testing.T) {
			s := newTestStore(t)
			ctx := context.Background()
			for i, row := range c.rows {
				require.NoError(t, s.AppendTaskCommit(ctx, TaskCommitInsert{
					TaskID: fmt.Sprintf("LBL-%d", i+1), CommitHash: "shared", Origin: origins[row],
				}))
			}
			got, err := s.CommitDelivery(ctx, "shared")
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
}

// A ledger that cannot be read is an error, never an empty list or no label.
// Refs: MGIT-323.6
func TestDeliveryReads_AnUnreadableLedgerIsAnError(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	require.NoError(t, s.AddCommitToTask(ctx, "LBL-1", "host", "h", "a", 0))
	require.NoError(t, s.Close())

	rows, err := s.GetLabeledTaskCommits(ctx, "LBL-1")
	require.Error(t, err)
	assert.Nil(t, rows)
	label, err := s.CommitDelivery(ctx, "host")
	require.ErrorContains(t, err, "delivery of commit host")
	assert.Empty(t, label)
}
