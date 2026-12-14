//go:build linux

package firecracker

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/controlproto"
	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/reviewbind"
	"github.com/hyper-swe/mgit/internal/sandboxd"
	"github.com/hyper-swe/mgit/internal/sandboxd/egress"
	"github.com/hyper-swe/mgit/internal/sandboxd/reviewsvc"
)

// guestRecordingBindings is the daemon's binder, noting which guest each review
// attached to.
type guestRecordingBindings struct {
	reviewsvc.Bindings
	ids []string
}

func (b *guestRecordingBindings) Attach(ctx context.Context, in reviewsvc.AttachInput) (func(context.Context) error, error) {
	b.ids = append(b.ids, in.GuestID)
	return b.Bindings.Attach(ctx, in)
}

// TestE2E_ReviewRun_EgressByNameReachesEveryResolvedAddress runs reviews on a
// real firecracker guest with the binder the daemon uses. The mapping names a
// host, and the binder resolves it on the host side to two public addresses
// and one in a denied range. The reviewer reaches both public addresses on
// port 443. It does not reach the denied one, an address the name did not
// resolve to, or another port; each of those flows arrives at the host stack
// and is recorded as denied. When a run ends, the stack and the tap are gone.
// Refs: FEAT-3.347.9, SEC-05
func TestE2E_ReviewRun_EgressByNameReachesEveryResolvedAddress(t *testing.T) {
	kernel, rootfs := requireE2EGuest(t)
	requireNetRoot(t)
	clock := func() time.Time { return time.Now().UTC() }
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	mgr, ref, _ := e2eBootGuest(t, kernel, rootfs, sandboxd.NewPeerBinder(logger), clock, logger)
	ctx := context.Background()
	digest := busyboxDigest(t, mgr, ref)

	const host = "review.allowed.test"
	second := netip.MustParseAddr("140.82.112.4")
	unresolved := netip.MustParseAddr("140.82.112.5")
	denied := netip.MustParseAddr("169.254.169.254")

	// The stand-in answers every flow the stack authorizes, so only the policy
	// stands between the reviewer and any destination below.
	target, connections := httpStandIn(t)
	var mu sync.Mutex
	var dialed []string
	audit := &recordingEgressAudit{}
	runner, err := egress.NewRunner(egress.RunnerConfig{
		Audit: audit,
		Lookup: func(context.Context, string) ([]netip.Addr, error) {
			return nil, egress.ErrNXDOMAIN
		},
		Dial: func(ctx context.Context, ip netip.Addr, port int) (net.Conn, error) {
			mu.Lock()
			dialed = append(dialed, net.JoinHostPort(ip.String(), strconv.Itoa(port)))
			mu.Unlock()
			var d net.Dialer
			return d.DialContext(ctx, "tcp", target.Addr().String())
		},
		Clock:           clock,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		ProxyPort:       hostProxyPort,
		DNSPort:         hostDNSPort,
		TransparentPort: hostTransparentPort,
	})
	require.NoError(t, err)

	var asked []string
	guests := &guestRecordingBindings{}
	guests.Bindings = reviewbind.New(reviewbind.Config{
		Lookup: func(_ context.Context, name string) ([]netip.Addr, error) {
			mu.Lock()
			asked = append(asked, name)
			mu.Unlock()
			return []netip.Addr{allowedTestIP, denied, second}, nil
		},
	})
	rig := newReviewRig(t, ref, digest, clock)
	rig.svc.WithRunner(reviewsvc.RunnerConfig{
		Manager: mgr, Backend: model.BackendKVM,
		Bindings: guests,
		Egress:   reviewEgressStack{EgressController: NewEgressController(runner), Runner: runner},
	})

	// run does one review whose reviewer fetches ip:port, and returns the result.
	run := func(id string, ip netip.Addr, port string) controlproto.ReviewResult {
		t.Helper()
		rig.install(id, "host:"+host, reviewFetch(ip, port)...)
		raw, err := rig.svc.RunReview(ctx, rig.prepare(id))
		require.NoError(t, err)
		var res controlproto.ReviewResult
		require.NoError(t, json.Unmarshal(raw, &res))
		return res
	}

	for i, ip := range []netip.Addr{allowedTestIP, second} {
		res := run("byname-ok-"+strconv.Itoa(i), ip, "443")
		assert.Equal(t, 0, res.ExitCode, "%s: %s", ip, res.Stderr)
		assert.Contains(t, string(res.Stdout), reviewEgressBody, "the resolved address %s was not reached", ip)
	}

	refused := []struct {
		id   string
		ip   netip.Addr
		port string
	}{
		{"byname-denied-range", denied, "443"},
		{"byname-unresolved", unresolved, "443"},
		{"byname-other-port", allowedTestIP, "444"},
	}
	for _, c := range refused {
		res := run(c.id, c.ip, c.port)
		assert.NotZero(t, res.ExitCode, "%s answered: %s", c.id, res.Stdout)
		assert.NotContains(t, string(res.Stdout), reviewEgressBody, c.id)
		// A recorded denial shows the flow reached the host stack: the refusal
		// is the policy's, not a guest with no route to the address.
		port, err := strconv.Atoi(c.port)
		require.NoError(t, err)
		recorded := false
		for _, r := range audit.snapshot() {
			recorded = recorded || r.Decision == "deny" && r.DestIP == c.ip.String() && r.DestPort == port
		}
		assert.True(t, recorded, "%s: no denial was recorded for %s:%s", c.id, c.ip, c.port)
	}

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{
		net.JoinHostPort(allowedTestIP.String(), "443"), net.JoinHostPort(second.String(), "443"),
	}, dialed, "the host dialed something other than the two resolved public addresses")
	assert.Equal(t, 2, connections())
	require.Len(t, asked, 2+len(refused), "each review resolves the policy's host once")
	for _, name := range asked {
		assert.Equal(t, host, name)
	}
	require.Len(t, guests.ids, 2+len(refused))
	for _, id := range guests.ids {
		assertReviewStackGone(t, runner, id)
	}
}
