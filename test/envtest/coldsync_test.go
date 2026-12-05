//go:build envtest

package envtest

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/SeptBlast/spar/internal/core"
	"github.com/SeptBlast/spar/internal/stream"
)

// podRequest is one pods request seen by podRecorder.
type podRequest struct {
	query      string
	compressed bool // the response body was gzip on the wire
}

// podRecorder records requests to the pods collection.
type podRecorder struct {
	mu   sync.Mutex
	reqs []podRequest
}

func (r *podRecorder) wrap(rt http.RoundTripper) http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		resp, err := rt.RoundTrip(req)
		if err == nil && strings.HasSuffix(req.URL.Path, "/pods") {
			r.mu.Lock()
			// net/http sets Uncompressed when it transparently gunzipped.
			r.reqs = append(r.reqs, podRequest{query: req.URL.RawQuery, compressed: resp.Uncompressed})
			r.mu.Unlock()
		}
		return resp, err
	})
}

func (r *podRecorder) list() []podRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]podRequest(nil), r.reqs...)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// createPods creates n pods in a fresh namespace and returns its name.
func createPods(t *testing.T, base string, n int) string {
	t.Helper()
	ns := createNamespace(t, base)
	for i := range n {
		_, err := adminKube.CoreV1().Pods(ns).Create(context.Background(), podSpec(fmt.Sprintf("p-%04d", i), nil), metav1.CreateOptions{})
		require.NoError(t, err)
	}
	return ns
}

func podTiming(t *testing.T, b *backend) core.SyncTiming {
	t.Helper()
	d, err := b.core.Debug(context.Background())
	require.NoError(t, err)
	for _, st := range d.Timings {
		if st.GVR == "/v1, Resource=pods" {
			return st
		}
	}
	require.Failf(t, "no pods SyncTiming", "%+v", d.Timings)
	return core.SyncTiming{}
}

// TestColdSyncUsesCompressedList is the Task 27 regression test. With the
// WatchListClient gate on (as Bootstrap sets it), informers must still do
// their initial sync with a LIST, because kube-apiserver gzip-compresses
// LIST responses but never watch streams: on prod-01 a WatchList pods sync
// moved 48 MB on the wire in 19-40s versus 6 MB in ~1s for the LIST.
func TestColdSyncUsesCompressedList(t *testing.T) {
	// Enough pods for the list to exceed the apiserver's 128 KiB
	// compression threshold.
	const n = 300
	createPods(t, "coldsync", n)
	rec := &podRecorder{}
	b := adminBackend(t, backendOpts{wrap: rec.wrap})

	sub, err := b.core.Subscribe(context.Background(), stream.Query{Clusters: []string{b.id}, GVR: podsGVR})
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.core.Unsubscribe(context.Background(), sub) })

	st := podTiming(t, b)
	require.False(t, st.WatchList, "initial sync must not use WatchList: %+v", st)
	require.GreaterOrEqual(t, st.Pages, 1)
	require.GreaterOrEqual(t, st.Objects, int64(n))

	var lists int
	for _, r := range rec.list() {
		require.NotContains(t, r.query, "sendInitialEvents=true", "WatchList request issued")
		if !strings.Contains(r.query, "watch=true") {
			lists++
			require.True(t, r.compressed, "initial LIST response was not gzip-compressed (%s)", r.query)
		}
	}
	require.Equal(t, st.Pages, lists)
}

// TestColdSyncWatchListOptIn checks that cache.Options.WatchList turns
// WatchList streaming back on and that SyncTiming reports it.
func TestColdSyncWatchListOptIn(t *testing.T) {
	createPods(t, "coldsync-wl", 5)
	rec := &podRecorder{}
	b := adminBackend(t, backendOpts{wrap: rec.wrap, watchList: true})

	sub, err := b.core.Subscribe(context.Background(), stream.Query{Clusters: []string{b.id}, GVR: podsGVR})
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.core.Unsubscribe(context.Background(), sub) })

	st := podTiming(t, b)
	require.True(t, st.WatchList, "%+v", st)
	require.Zero(t, st.Pages)
	var streamed bool
	for _, r := range rec.list() {
		streamed = streamed || strings.Contains(r.query, "sendInitialEvents=true")
	}
	require.True(t, streamed, "no WatchList request seen")
}
