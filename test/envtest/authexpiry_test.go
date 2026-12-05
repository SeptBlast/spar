//go:build envtest

package envtest

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/stream"
)

// envtest cannot expire a token (its users authenticate with client
// certificates), so the server's 401 is simulated at the HTTP layer of the
// backend's real client stack: once revoked, every request except /version
// gets the Status body kube-apiserver returns for a rejected token.
type revoker struct {
	revoked atomic.Bool
	lists   atomic.Int64

	mu      sync.Mutex
	watches []io.Closer
}

// revoke rejects every later request and ends the open watch streams, as an
// API server does when the token behind them stops being valid, so that the
// reflectors re-list and meet the 401.
func (r *revoker) revoke() {
	r.revoked.Store(true)
	r.mu.Lock()
	ws := r.watches
	r.watches = nil
	r.mu.Unlock()
	for _, w := range ws {
		_ = w.Close()
	}
}

func (r *revoker) wrap(next http.RoundTripper) http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if r.revoked.Load() && !strings.HasSuffix(req.URL.Path, "/version") {
			if req.URL.Query().Get("watch") == "" {
				r.lists.Add(1)
			}
			body := `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"Unauthorized","reason":"Unauthorized","code":401}`
			return &http.Response{
				StatusCode: http.StatusUnauthorized, Status: "401 Unauthorized", Proto: req.Proto,
				Header:  http.Header{"Content-Type": {"application/json"}},
				Body:    io.NopCloser(strings.NewReader(body)),
				Request: req,
			}, nil
		}
		resp, err := next.RoundTrip(req)
		if err == nil && req.URL.Query().Get("watch") != "" {
			r.mu.Lock()
			r.watches = append(r.watches, resp.Body)
			r.mu.Unlock()
		}
		return resp, err
	})
}

func TestEnvtestRevokedCredentialsMarkAuthExpired(t *testing.T) {
	ctx := context.Background()
	ns := createNamespace(t, "revoke")
	_, err := adminKube.CoreV1().Pods(ns).Create(ctx, podSpec("p1", nil), metav1.CreateOptions{})
	require.NoError(t, err)

	rv := &revoker{}
	b := adminBackend(t, backendOpts{wrap: rv.wrap})
	sub, err := b.core.Subscribe(ctx, stream.Query{Clusters: []string{b.id}, GVR: podsGVR, Namespaces: []string{ns}})
	require.NoError(t, err)
	d, err := b.core.Debug(ctx)
	require.NoError(t, err)
	require.Positive(t, d.ActiveInformers)

	rv.revoke()
	require.Eventually(t, func() bool {
		cs, _ := b.core.ListClusters(ctx)
		return len(cs) == 1 && cs[0].State == cluster.AuthExpired
	}, 10*time.Second, 20*time.Millisecond)

	require.Eventually(t, func() bool {
		d, _ := b.core.Debug(ctx)
		return d.ActiveInformers == 0
	}, 5*time.Second, 10*time.Millisecond)
	b.ev.mu.Lock()
	var got *apierr.Error
	for _, e := range b.ev.events {
		if e.Type == stream.EventError && e.SubID == sub {
			got = e.Error
		}
	}
	b.ev.mu.Unlock()
	require.NotNil(t, got)
	require.Equal(t, apierr.AuthExpired, got.Code)

	n := rv.lists.Load()
	time.Sleep(1800 * time.Millisecond) // > reflector first backoff (0.8-1.6s)
	require.Equal(t, n, rv.lists.Load(), "no LIST after auth_expired")
}
