package main

import (
	"bytes"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/reviewbind"
)

// A libkrun review guest shares the composed base from the host, and the files
// in it keep the host user's ids and carry no permission for others. The
// reviewer therefore runs as the daemon user's own uid and gid. The share is
// read-only on the host side, which is what protects the base. A daemon that
// runs as root never hands id 0 to the reviewer. Refs: FEAT-3.347.1.13
func TestReviewRunnerConfig_ReviewerIdentity(t *testing.T) {
	cases := []struct {
		name             string
		backend          string
		hostUID, hostGID int
		wantUID, wantGID int // zero means the unprivileged default
	}{
		{"libkrun takes the daemon user's ids", model.BackendLibkrun, 1000, 1001, 1000, 1001},
		{"libkrun under root keeps the default", model.BackendLibkrun, 0, 0, 0, 0},
		{"libkrun under root with another group keeps the default", model.BackendLibkrun, 0, 1001, 0, 0},
		{"libkrun with the root group takes the uid only", model.BackendLibkrun, 1000, 0, 1000, 0},
		{"a host without numeric ids keeps the default", model.BackendLibkrun, -1, -1, 0, 0},
		{"a launch-time image backend keeps the default", model.BackendKVM, 1000, 1001, 0, 0},
		{"the container fallback keeps the default", model.BackendContainer, 1000, 1001, 0, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, err := reviewRunnerConfig(nil, c.backend, c.hostUID, c.hostGID, -1, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.ReviewerUID != c.wantUID || cfg.ReviewerGID != c.wantGID {
				t.Errorf("reviewer ids = %d:%d, want %d:%d", cfg.ReviewerUID, cfg.ReviewerGID, c.wantUID, c.wantGID)
			}
			// The credential file is readable by one group: it must be the
			// group the reviewer runs with.
			want := reviewbind.New(reviewbind.Config{ReviewerGID: c.wantGID})
			if !reflect.DeepEqual(cfg.Bindings, want) {
				t.Errorf("the credential group does not follow the reviewer: got %+v, want %+v", cfg.Bindings, want)
			}
		})
	}
}

// A libkrun daemon that runs as root cannot give the reviewer the owner's id,
// so a review there cannot enter a host-owned base. The daemon says so when it
// starts. Refs: FEAT-3.347.1.13
func TestReviewRunnerConfig_ARootDaemonSaysTheReviewerCannotOwnTheBase(t *testing.T) {
	for _, c := range []struct {
		backend string
		hostUID int
		warns   bool
	}{
		{model.BackendLibkrun, 0, true},
		{model.BackendLibkrun, 1000, false},
		{model.BackendKVM, 0, false},
	} {
		var logs bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logs, nil))
		if _, err := reviewRunnerConfig(nil, c.backend, c.hostUID, c.hostUID, -1, "", logger); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(logs.String(), "runs as root"); got != c.warns {
			t.Errorf("backend %s uid %d: warned = %v, want %v (%q)", c.backend, c.hostUID, got, c.warns, logs.String())
		}
	}
}
