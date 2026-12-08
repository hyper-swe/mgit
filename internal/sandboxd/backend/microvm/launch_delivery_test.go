package microvm

import (
	"context"
	"testing"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/stretchr/testify/require"
)

type deliveryTestHypervisor struct{ vm VM }

func (h deliveryTestHypervisor) CreateVM(VMConfig) (VM, error) { return h.vm, nil }

// This host-side VM handle can report the delivery only after it starts.
type deliveryTestVM struct {
	fakeVM
	report model.LeaseDelivery
}

func (v *deliveryTestVM) LaunchedLeaseDelivery() model.LeaseDelivery {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.started {
		return ""
	}
	return v.report
}

func TestLaunchReturnsPerVMReviewDelivery(t *testing.T) {
	const copied = model.LeaseDeliveryReadonlyCopy
	for _, tc := range []struct {
		name   string
		review bool
		vm     VM
		want   model.LeaseDelivery
	}{
		{"confirmed copy", true, &deliveryTestVM{report: copied}, copied},
		{"no report", true, &deliveryTestVM{}, ""},
		{"no reporter", true, &fakeVM{}, ""},
		{"ordinary launch", false, &deliveryTestVM{report: copied}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := testManager(t, deliveryTestHypervisor{tc.vm})
			m.cfg.Backend = model.BackendLibkrun
			m.cfg.LeaseDelivery = copied // Same declaration for every case.
			root := t.TempDir()
			m.cfg.Resolve = func(string) (ImagePaths, error) { return ImagePaths{RootfsPath: root}, nil }
			opts := launchOpts("review-delivery", model.NetworkModeNone)
			opts.WorktreePath = t.TempDir()
			opts.ReviewLease, opts.NoGuestRepo = tc.review, tc.review
			info, err := m.Launch(context.Background(), opts)
			require.NoError(t, err)
			require.Equal(t, tc.want, info.LeaseDelivery, "launch result must reflect this VM, not the manager declaration")
		})
	}
}
