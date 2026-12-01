package guestbase

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// MGIT-145: a registry 5xx or a reset connection failed the whole pull.

// flakyPull is one image behind a registry whose answers a test can spoil.
type flakyPull struct {
	t      *testing.T
	ref    Ref
	layer  string
	dest   string
	lines  []string
	reg    *fakeRegistry
	client *http.Client // nil uses the pull's own client
	mu     sync.Mutex
	counts map[string]int
}

// fault spoils the nth request (from 1) of one kind, "manifests", "config",
// "token" or the layer digest, and reports whether it answered the request itself.
type fault func(w http.ResponseWriter, kind string, n int) bool

func newFlakyPull(t *testing.T, spoil fault) *flakyPull {
	t.Helper()
	reg, srv, ref, layer := singleImageWithLayer(t, map[string]string{"bin/sh": "#!/bin/sh"})
	t.Cleanup(srv.Close)
	config := ""
	for digest := range reg.blobs {
		if digest != layer {
			config = digest
		}
	}
	p := &flakyPull{t: t, reg: reg, ref: ref, layer: layer, dest: filepath.Join(t.TempDir(), "base"), counts: map[string]int{}}
	registry := srv.Config.Handler
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		if strings.Contains(r.URL.Path, "/manifests/") {
			kind = "manifests"
		}
		if strings.HasSuffix(r.URL.Path, "/blobs/"+config) {
			kind = "config"
		}
		p.mu.Lock()
		p.counts[kind]++
		n := p.counts[kind]
		p.mu.Unlock()
		if spoil != nil && spoil(w, kind, n) {
			return
		}
		registry.ServeHTTP(w, r)
	})
	return p
}

func (p *flakyPull) pull(ctx context.Context) error {
	_, err := Pull(ctx, p.ref, p.dest, PullOptions{PlainHTTP: true, HTTPClient: p.client, Progress: func(line string) {
		p.lines = append(p.lines, line)
	}})
	return err
}

func (p *flakyPull) requests(kind string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.counts[kind]
}

func (p *flakyPull) retryLines() []string {
	var found []string
	for _, line := range p.lines {
		if strings.Contains(line, "trying again in") {
			found = append(found, line)
		}
	}
	return found
}

// quickRetries shortens the waits and keeps their number.
func quickRetries(t *testing.T) {
	t.Helper()
	saved := pullRetryDelays
	quick := make([]time.Duration, len(saved))
	for i := range quick {
		quick[i] = time.Millisecond
	}
	pullRetryDelays = quick
	t.Cleanup(func() { pullRetryDelays = saved })
}

// firstLayerRequest spoils the first request for the layer.
func firstLayerRequest(p **flakyPull, answer func(w http.ResponseWriter)) fault {
	return func(w http.ResponseWriter, kind string, n int) bool {
		if kind != (*p).layer || n != 1 {
			return false
		}
		answer(w)
		return true
	}
}

// dropConnection ends the exchange with no answer, as a reset connection does.
func dropConnection(w http.ResponseWriter) {
	conn, _, err := w.(http.Hijacker).Hijack()
	if err == nil {
		_ = conn.Close()
	}
}

func assertPulled(t *testing.T, dest string) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(dest, "bin", "sh")) //nolint:gosec // test-owned temp dir
	require.NoError(t, err)
	assert.Equal(t, "#!/bin/sh", string(body))
	beside, err := os.ReadDir(filepath.Dir(dest))
	require.NoError(t, err)
	assert.Len(t, beside, 1, "no download file is left beside the base")
}

func TestPullRetry_APassingFailureIsTriedAgainAndSaidSo(t *testing.T) {
	for name, answer := range map[string]func(http.ResponseWriter){
		"a 503":             func(w http.ResponseWriter) { w.WriteHeader(http.StatusServiceUnavailable) },
		"too many requests": func(w http.ResponseWriter) { w.WriteHeader(http.StatusTooManyRequests) },
		"a download cut short": func(w http.ResponseWriter) {
			w.Header().Set("Content-Length", "4096")
			_, _ = w.Write([]byte("only the start"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			quickRetries(t)
			var p *flakyPull
			p = newFlakyPull(t, firstLayerRequest(&p, answer))

			require.NoError(t, p.pull(context.Background()))

			assertPulled(t, p.dest)
			assert.Equal(t, 2, p.requests(p.layer))
			require.Len(t, p.retryLines(), 1, "%v", p.lines)
			assert.Contains(t, p.retryLines()[0], "attempt 1 of 4")
		})
	}
}

func TestPullRetry_AManifestRequestIsTriedAgainToo(t *testing.T) {
	quickRetries(t)
	p := newFlakyPull(t, func(w http.ResponseWriter, kind string, n int) bool {
		if kind != "manifests" || n != 1 {
			return false
		}
		w.WriteHeader(http.StatusBadGateway)
		return true
	})

	require.NoError(t, p.pull(context.Background()))

	assertPulled(t, p.dest)
	assert.Len(t, p.retryLines(), 1, "%v", p.lines)
}

// A connection that drops with no answer is tried again. This is the pull's
// first request, on a new connection: on a connection it has used before, Go's
// HTTP client sends a GET again by itself, and no retry of mgit's is needed.
func TestPullRetry_ADroppedConnectionIsTriedAgain(t *testing.T) {
	quickRetries(t)
	p := newFlakyPull(t, func(w http.ResponseWriter, kind string, n int) bool {
		if kind != "manifests" || n != 1 {
			return false
		}
		dropConnection(w)
		return true
	})

	require.NoError(t, p.pull(context.Background()))

	assertPulled(t, p.dest)
	assert.Equal(t, 2, p.requests("manifests"))
	assert.Len(t, p.retryLines(), 1, "%v", p.lines)
}

// firstOf spoils the first request of one kind.
func firstOf(kind string, answer func(w http.ResponseWriter)) fault {
	return func(w http.ResponseWriter, got string, n int) bool {
		if got != kind || n != 1 {
			return false
		}
		answer(w)
		return true
	}
}

// cutShort promises more bytes than it sends.
func cutShort(w http.ResponseWriter) {
	w.Header().Set("Content-Length", "4096")
	_, _ = w.Write([]byte("only the start"))
}

func unavailable(w http.ResponseWriter) { w.WriteHeader(http.StatusServiceUnavailable) }

// assertRetriedOnce requires one retry line of mgit's own, naming the cause,
// and a second request of the spoiled kind.
func assertRetriedOnce(t *testing.T, p *flakyPull, kind, cause string) {
	t.Helper()
	require.Len(t, p.retryLines(), 1, "%v", p.lines)
	assert.Contains(t, p.retryLines()[0], cause)
	assert.Equal(t, 2, p.requests(kind))
}

func TestPullRetry_AManifestCutShortIsTriedAgain(t *testing.T) {
	quickRetries(t)
	p := newFlakyPull(t, firstOf("manifests", cutShort))

	require.NoError(t, p.pull(context.Background()))

	assertPulled(t, p.dest)
	assertRetriedOnce(t, p, "manifests", "read manifest")
}

// An unreadable image config does not fail a pull, so the retry is seen in the
// requests and the progress lines.
func TestPullRetry_TheImageConfigIsTriedAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		answer func(http.ResponseWriter)
		cause  string
	}{
		"a 503":            {unavailable, "503"},
		"a body cut short": {cutShort, "read image config"},
	} {
		t.Run(name, func(t *testing.T) {
			quickRetries(t)
			p := newFlakyPull(t, firstOf("config", tc.answer))

			require.NoError(t, p.pull(context.Background()))

			assertPulled(t, p.dest)
			assertRetriedOnce(t, p, "config", tc.cause)
			assert.NotContains(t, strings.Join(p.lines, "\n"), "image config unreadable")
		})
	}
}

// Every request here is on a new connection: on a used one, Go's HTTP client
// would send a dropped GET again by itself and hide what mgit does.
func TestPullRetry_TheTokenRequestIsTriedAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		answer func(http.ResponseWriter)
		cause  string
	}{
		"a dropped connection": {dropConnection, "fetch token from"},
		"a 503":                {unavailable, "token endpoint"},
	} {
		t.Run(name, func(t *testing.T) {
			quickRetries(t)
			p := newFlakyPull(t, firstOf("token", tc.answer))
			p.reg.requireToken = true
			p.client = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}

			require.NoError(t, p.pull(context.Background()))

			assertPulled(t, p.dest)
			assertRetriedOnce(t, p, "token", tc.cause)
		})
	}
}

// A disk that will not take a layer's bytes ends the pull at once: another
// download cannot mend it.
func TestPullRetry_AWriteFailureIsFinal(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs /dev/full, a path that opens and takes no bytes")
	}
	quickRetries(t)
	p := newFlakyPull(t, nil)
	var lines []string
	c := newClient(PullOptions{PlainHTTP: true, Progress: func(line string) { lines = append(lines, line) }})
	ctx := context.Background()

	err := c.retrying(ctx, "layer", func() error {
		return c.downloadLayerOnce(ctx, p.ref, descriptor{Digest: p.layer}, "/dev/full")
	})

	require.ErrorIs(t, err, syscall.ENOSPC)
	assert.ErrorContains(t, err, "write layer")
	assert.Empty(t, lines)
	assert.Equal(t, 1, p.requests(p.layer))
}

// The next attempt starts clean: nothing from a download whose bytes were
// wrong reaches the base.
func TestPullRetry_NothingFromAWrongDownloadReachesTheBase(t *testing.T) {
	quickRetries(t)
	wrong := layerTarGz(t, map[string]string{"bin/sh": "#!/bin/EVIL", "bin/extra": "left behind"})
	var p *flakyPull
	p = newFlakyPull(t, firstLayerRequest(&p, func(w http.ResponseWriter) { _, _ = w.Write(wrong) }))

	require.NoError(t, p.pull(context.Background()))

	assertPulled(t, p.dest)
	assert.NoFileExists(t, filepath.Join(p.dest, "bin", "extra"))
}

// A registry that keeps failing ends the pull after the last attempt, as an
// outage, with the last cause and nothing extracted or left beside the base.
func TestPullRetry_ExhaustionFailsAsAnOutage(t *testing.T) {
	for name, answer := range map[string]struct {
		write func(http.ResponseWriter)
		cause string
	}{
		"always 503": {func(w http.ResponseWriter) { w.WriteHeader(http.StatusServiceUnavailable) }, "503"},
		"always the wrong bytes": {func(w http.ResponseWriter) {
			_, _ = w.Write(layerTarGz(t, map[string]string{"bin/extra": "never extracted"}))
		}, "digest mismatch"},
	} {
		t.Run(name, func(t *testing.T) {
			quickRetries(t)
			var p *flakyPull
			p = newFlakyPull(t, func(w http.ResponseWriter, kind string, _ int) bool {
				if kind != p.layer {
					return false
				}
				answer.write(w)
				return true
			})

			err := p.pull(context.Background())

			require.ErrorContains(t, err, "gave up after 4 attempts")
			assert.ErrorContains(t, err, "outage")
			assert.ErrorContains(t, err, answer.cause)
			assert.Equal(t, 4, p.requests(p.layer))
			assert.Len(t, p.retryLines(), 3)
			assert.NoDirExists(t, filepath.Join(p.dest, "bin"))
			beside, err := os.ReadDir(filepath.Dir(p.dest))
			require.NoError(t, err)
			require.Len(t, beside, 1, "no download file is left beside the base")
		})
	}
}

// A refusal another attempt cannot mend is final at once.
func TestPullRetry_ARefusalIsNotTriedAgain(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusForbidden} {
		quickRetries(t)
		var p *flakyPull
		p = newFlakyPull(t, func(w http.ResponseWriter, kind string, _ int) bool {
			if kind != p.layer {
				return false
			}
			w.WriteHeader(status)
			return true
		})

		err := p.pull(context.Background())

		require.Error(t, err)
		assert.NotContains(t, err.Error(), "outage", "%d", status)
		assert.Equal(t, 1, p.requests(p.layer), "%d", status)
	}
}

// A canceled pull stops during a wait and says it was canceled.
func TestPullRetry_CancellingEndsTheWait(t *testing.T) {
	saved := pullRetryDelays
	pullRetryDelays = []time.Duration{time.Hour}
	t.Cleanup(func() { pullRetryDelays = saved })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var p *flakyPull
	p = newFlakyPull(t, func(w http.ResponseWriter, kind string, _ int) bool {
		if kind != p.layer {
			return false
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		time.AfterFunc(50*time.Millisecond, cancel)
		return true
	})
	done := make(chan error, 1)
	go func() { done <- p.pull(ctx) }()

	select {
	case err := <-done:
		require.Error(t, err)
		assert.True(t, errors.Is(err, context.Canceled), "%v", err)
		assert.ErrorContains(t, err, "503", "the last failure is still named")
	case <-time.After(30 * time.Second):
		t.Fatal("the pull kept waiting after it was canceled")
	}
}

// The waits are bounded in number and each is longer than the one before.
func TestPullRetry_TheWaitsWiden(t *testing.T) {
	require.Len(t, pullRetryDelays, 3)
	for i := 1; i < len(pullRetryDelays); i++ {
		assert.Greater(t, pullRetryDelays[i], pullRetryDelays[i-1])
	}
}
