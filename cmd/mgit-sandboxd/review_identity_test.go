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

// A libkrun review guest shares the composed base from the host. The reviewer
// is a user of its own, never the daemon's, in the daemon's group: the base
// grants that group read and search, and the reviewer owns nothing it reads.
// Where no such identity exists (a root daemon, the root group, a daemon that
// already runs under the reviewer's id) the default stays, which cannot enter
// the base. Refs: FEAT-3.347.1.13
func TestReviewRunnerConfig_ReviewerIdentity(t *testing.T) {
	cases := []struct {
		name             string
		backend          string
		hostUID, hostGID int
		wantUID, wantGID int // zero means the unprivileged default
	}{
		{"libkrun takes the reviewer id and the daemon group", model.BackendLibkrun, 1000, 1001, model.LibkrunReviewerUID, 1001},
		{"libkrun under root keeps the default", model.BackendLibkrun, 0, 0, 0, 0},
		{"libkrun under root with another group keeps the default", model.BackendLibkrun, 0, 1001, 0, 0},
		{"libkrun with the root group keeps the default", model.BackendLibkrun, 1000, 0, 0, 0},
		{"a daemon under the reviewer id keeps the default", model.BackendLibkrun, model.LibkrunReviewerUID, 1001, 0, 0},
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

// A libkrun daemon that has no reviewer identity to give cannot run a review
// on a host-owned base. It says so, and why, when it starts.
// Refs: FEAT-3.347.1.13
func TestReviewRunnerConfig_SaysWhyTheReviewerCannotEnterTheBase(t *testing.T) {
	for _, c := range []struct {
		backend          string
		hostUID, hostGID int
		says             string // empty means nothing is said
	}{
		{model.BackendLibkrun, 0, 0, "runs as root"},
		{model.BackendLibkrun, 1000, 0, "root group"},
		{model.BackendLibkrun, model.LibkrunReviewerUID, 1000, "already runs under the reviewer's id"},
		{model.BackendLibkrun, 1000, 1000, ""},
		{model.BackendKVM, 0, 0, ""},
	} {
		var logs bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logs, nil))
		if _, err := reviewRunnerConfig(nil, c.backend, c.hostUID, c.hostGID, -1, "", logger); err != nil {
			t.Fatal(err)
		}
		if c.says == "" && logs.Len() != 0 || !strings.Contains(logs.String(), c.says) {
			t.Errorf("backend %s ids %d:%d: log %q, want %q", c.backend, c.hostUID, c.hostGID, logs.String(), c.says)
		}
	}
}
