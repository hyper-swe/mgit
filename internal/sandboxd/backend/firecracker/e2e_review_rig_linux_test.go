//go:build linux

package firecracker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/controlproto"
	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/reviewprep"
	"github.com/hyper-swe/mgit/internal/sandboxd/attest"
	"github.com/hyper-swe/mgit/internal/sandboxd/backend/microvm"
	"github.com/hyper-swe/mgit/internal/sandboxd/egress"
	"github.com/hyper-swe/mgit/internal/sandboxd/reviewsvc"
)

// busyboxDigest reads the digest of the guest's busybox, the entrypoint every
// review mapping in these tests names.
func busyboxDigest(t *testing.T, mgr *microvm.Manager, ref string) string {
	t.Helper()
	ctx := context.Background()
	probe, err := mgr.Launch(ctx, model.SandboxLaunchOptions{
		TaskID: "REVIEW-DIGEST", WorktreePath: t.TempDir(), ImageRef: ref,
		Network: model.NetworkPolicy{Mode: model.NetworkModeNone}, CPUs: 1, MemoryMB: 256, NoGuestRepo: true,
	})
	require.NoError(t, err)
	sum, err := mgr.Exec(ctx, probe.ID, model.ExecRequest{Command: []string{"/bin/busybox", "sha256sum", "/bin/busybox"}, Timeout: 60 * time.Second})
	require.NoError(t, err)
	require.Zero(t, sum.ExitCode, string(sum.Stderr))
	digest := strings.Fields(string(sum.Stdout))[0]
	require.NoError(t, mgr.Remove(ctx, probe.ID, true))
	return digest
}

// reviewRig is a run service over its own host root, with the two steps a
// review needs before it runs: installing a mapping and preparing a request.
type reviewRig struct {
	svc     *reviewsvc.Service
	install func(id, policy string, argv ...string)
	prepare func(id string) controlproto.ReviewRunArgs
}

func newReviewRig(t *testing.T, ref, digest string, clock func() time.Time) reviewRig {
	t.Helper()
	ctx := context.Background()
	hostRoot := t.TempDir()
	require.NoError(t, attest.GenerateKey(ctx, hostRoot, reviewKeyAudit{}))
	svc, err := reviewsvc.New(hostRoot, clock)
	require.NoError(t, err)

	install := func(id, policy string, argv ...string) {
		t.Helper()
		raw, err := json.Marshal(reviewprep.Mapping{
			Schema: reviewprep.MapSchema, ID: id, BindingSHA256: strings.Repeat("b", 64), ImageDigest: imageDigestOf(ref),
			GuestEntrypoint: "/bin/busybox", EntrypointSHA256: digest, Argv: argv, EgressPolicyID: policy,
		})
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Join(hostRoot, "review", "maps"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(hostRoot, "review", "maps", id+".json"), raw, 0o600))
	}
	prepare := func(id string) controlproto.ReviewRunArgs {
		t.Helper()
		bundle := t.TempDir()
		ev := []byte(`{"id":"` + id + `"}`)
		require.NoError(t, os.WriteFile(filepath.Join(bundle, "evidence.json"), ev, 0o600))
		h := sha256.Sum256(ev)
		nonce := "nonce-" + id + "-0123456789abcdef"
		raw, err := svc.PrepareReview(ctx, controlproto.ReviewPrepareArgs{
			Profile: reviewprep.Profile, Image: ref, MappingID: id, BindingDigest: strings.Repeat("b", 64),
			BundleDir: bundle, BundleDigest: hex.EncodeToString(h[:]), Nonce: nonce,
		})
		require.NoError(t, err)
		var att reviewprep.Attestation
		require.NoError(t, json.Unmarshal(raw, &att))
		return controlproto.ReviewRunArgs{
			Profile: reviewprep.Profile, Image: ref, MappingID: id, BindingDigest: strings.Repeat("b", 64),
			BundleDigest: hex.EncodeToString(h[:]), Nonce: nonce, Lease: att.Lease, MaxSeconds: 120,
		}
	}
	return reviewRig{svc: svc, install: install, prepare: prepare}
}

// reviewFetch is the reviewer's one exec (the launcher refuses fork): busybox
// wget to stdout, with no shell, no pipe and no file written.
func reviewFetch(ip netip.Addr, port string) []string {
	return []string{"wget", "-q", "-T", "8", "-O", "-", "http://" + ip.String() + ":" + port + "/"}
}

// assertReviewStackGone checks that a review guest's egress stack and tap ended
// with its run, which is what revokes the grants.
func assertReviewStackGone(t *testing.T, runner *egress.Runner, id string) {
	t.Helper()
	assert.False(t, runner.Running(id), "the egress stack outlived the review guest %s", id)
	_, err := os.Stat("/sys/class/net/" + egress.TapName(id))
	assert.True(t, os.IsNotExist(err), "the review guest's tap %s outlived it", egress.TapName(id))
}
