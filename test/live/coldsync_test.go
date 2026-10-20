//go:build live

// Package live holds read-only measurements against a real cluster. They run
// only with -tags live and SPAR_LIVE_CONTEXT set to a kubeconfig context:
//
//	SPAR_LIVE_CONTEXT=my-context go test -tags live -count=1 -v -run ColdSync ./test/live/
//
// Every request is a GET/LIST/WATCH, plus the SelfSubjectAccessReviews that
// Spar's normal subscribe path creates (they are not persisted).
package live

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	toolscache "k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/metrics"
	"k8s.io/utils/ptr"

	"github.com/SeptBlast/spar/internal/cache"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/core"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

const watchListEnv = "KUBE_FEATURE_WatchListClient"

// throttle accumulates client-side rate limiter waits (client-go reports
// every request's wait through metrics.RateLimiterLatency).
var throttle struct {
	total   atomic.Int64 // ns
	waited  atomic.Int64 // requests that waited > 1ms
	maxWait atomic.Int64 // ns
}

type limiterMetric struct{}

func (limiterMetric) Observe(_ context.Context, _ string, _ url.URL, d time.Duration) {
	throttle.total.Add(int64(d))
	if d > time.Millisecond {
		throttle.waited.Add(1)
	}
	for {
		cur := throttle.maxWait.Load()
		if int64(d) <= cur || throttle.maxWait.CompareAndSwap(cur, int64(d)) {
			return
		}
	}
}

func TestMain(m *testing.M) {
	// Same as core.Bootstrap: must precede any client construction.
	if _, set := os.LookupEnv(watchListEnv); !set {
		_ = os.Setenv(watchListEnv, "true")
	}
	metrics.Register(metrics.RegisterOpts{RateLimiterLatency: limiterMetric{}})
	os.Exit(m.Run())
}

// reqLog is one HTTP request seen by the recording transport.
type reqLog struct {
	method, path, query string
	start, ttfb, end    time.Duration // since recorder reset
	bytes               int64
	status              int
	contentType         string
}

type recorder struct {
	mu   sync.Mutex
	t0   time.Time
	reqs []*reqLog
}

func (r *recorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.t0, r.reqs = time.Now(), nil
}

func (r *recorder) snapshot() []reqLog {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]reqLog, 0, len(r.reqs))
	for _, l := range r.reqs {
		out = append(out, *l)
	}
	return out
}

func (r *recorder) wrap(rt http.RoundTripper) http.RoundTripper {
	return rtFunc(func(req *http.Request) (*http.Response, error) {
		r.mu.Lock()
		t0 := r.t0
		l := &reqLog{method: req.Method, path: req.URL.Path, query: req.URL.RawQuery, start: time.Since(t0)}
		r.reqs = append(r.reqs, l)
		r.mu.Unlock()
		resp, err := rt.RoundTrip(req)
		r.mu.Lock()
		l.ttfb = time.Since(t0)
		r.mu.Unlock()
		if err != nil {
			return resp, err
		}
		r.mu.Lock()
		l.status, l.contentType = resp.StatusCode, resp.Header.Get("Content-Type")
		r.mu.Unlock()
		resp.Body = &countingBody{ReadCloser: resp.Body, r: r, l: l, t0: t0}
		return resp, nil
	})
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type countingBody struct {
	io.ReadCloser
	r  *recorder
	l  *reqLog
	t0 time.Time
}

func (b *countingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.r.mu.Lock()
	b.l.bytes += int64(n)
	if err != nil {
		b.l.end = time.Since(b.t0)
	}
	b.r.mu.Unlock()
	return n, err
}

func (b *countingBody) Close() error {
	b.r.mu.Lock()
	if b.l.end == 0 {
		b.l.end = time.Since(b.t0)
	}
	b.r.mu.Unlock()
	return b.ReadCloser.Close()
}

type target struct {
	gvr        resources.GVR
	kind       string
	namespaced bool
}

var targets = []target{
	{resources.GVR{Version: "v1", Resource: "pods"}, "Pod", true},
	{resources.GVR{Group: "apps", Version: "v1", Resource: "replicasets"}, "ReplicaSet", true},
	{resources.GVR{Version: "v1", Resource: "nodes"}, "Node", false},
}

func ms(d time.Duration) string { return fmt.Sprintf("%dms", d.Milliseconds()) }

// TestColdSync measures each stage of a cold table subscription for pods,
// replicasets and nodes against SPAR_LIVE_CONTEXT, through Spar's real
// subscribe path, then decomposes the CPU stages offline from one raw LIST.
func TestColdSync(t *testing.T) {
	ctxName := os.Getenv("SPAR_LIVE_CONTEXT")
	if ctxName == "" {
		t.Skip("SPAR_LIVE_CONTEXT not set")
	}
	ctx := context.Background()
	rec := &recorder{t0: time.Now()}

	for _, tg := range targets {
		t.Run(tg.gvr.Resource, func(t *testing.T) {
			// A fresh manager per resource: fresh clients, rate limiter and cache.
			var snapRows atomic.Int64
			var snapAt atomic.Int64
			emit := func(ev event.Event) {
				if ev.Type == stream.EventSnapshot {
					if rows, ok := ev.Rows.([]stream.Row); ok {
						snapRows.Store(int64(len(rows)))
					}
					snapAt.Store(int64(time.Since(rec.t0)))
				}
			}
			clusters := cluster.NewManager(nil, cluster.DefaultSources(), emit, cluster.ManagerOptions{
				ProbeTimeout:  30 * time.Second,
				WrapTransport: rec.wrap,
			})
			defer clusters.Close()
			id := ""
			for _, info := range clusters.List() {
				if info.Name == ctxName {
					id = info.ID
				}
			}
			require.NotEmpty(t, id, "context %q not found in kubeconfig", ctxName)
			conn, err := clusters.Connect(ctx, id)
			require.NoError(t, err)
			t.Logf("rest.Config: QPS=%v Burst=%v ContentType=%q AcceptContentTypes=%q WatchListClient env=%q",
				conn.REST.QPS, conn.REST.Burst, conn.REST.ContentType, conn.REST.AcceptContentTypes, os.Getenv(watchListEnv))

			informers := cache.NewManager(func(cid string) (*cluster.Conn, bool) { return clusters.Get(cid) }, cache.Options{})
			defer informers.Shutdown()
			c := core.New(core.Deps{Clusters: clusters, Cache: informers, Emit: emit})
			defer c.Shutdown(5 * time.Second)

			// Network round trip.
			var rtts []string
			for range 3 {
				t0 := time.Now()
				require.NoError(t, conn.Kube.Discovery().RESTClient().Get().AbsPath("/version").Do(ctx).Error())
				rtts = append(rtts, ms(time.Since(t0)))
			}
			t.Logf("GET /version x3: %s", strings.Join(rtts, ", "))

			throttle.total.Store(0)
			throttle.waited.Store(0)
			throttle.maxWait.Store(0)
			rec.reset()
			t0 := time.Now()
			sub, err := c.Subscribe(ctx, stream.Query{Clusters: []string{id}, GVR: tg.gvr})
			require.NoError(t, err)
			total := time.Since(t0)
			defer func() { _ = c.Unsubscribe(ctx, sub) }()

			reqs := rec.snapshot()
			summarize(t, reqs, total)
			t.Logf("client-side throttling: %d requests waited, total %s, max %s",
				throttle.waited.Load(), ms(time.Duration(throttle.total.Load())), ms(time.Duration(throttle.maxWait.Load())))
			d, err := c.Debug(ctx)
			require.NoError(t, err)
			for _, st := range d.Timings {
				t.Logf("SyncTiming: %+v", st)
			}
			t.Logf("COLD SUBSCRIBE %s: total %s, snapshot rows %d (snapshot emitted at %s)",
				tg.gvr.Resource, ms(total), snapRows.Load(), ms(time.Duration(snapAt.Load())))

			offline(t, conn.REST, tg)
		})
	}
}

// summarize prints the requests of one subscribe, grouped by stage.
func summarize(t *testing.T, reqs []reqLog, total time.Duration) {
	t.Helper()
	type agg struct {
		n          int
		bytes      int64
		first, end time.Duration
		sum        time.Duration
	}
	groups := map[string]*agg{}
	var order []string
	for _, r := range reqs {
		var g string
		switch {
		case strings.Contains(r.path, "selfsubjectaccessreviews"):
			g = "ssar"
		case strings.Contains(r.query, "watch=true") && strings.Contains(r.query, "sendInitialEvents=true"):
			g = "watchlist-stream"
		case strings.Contains(r.query, "watch=true"):
			g = "watch"
		case r.path == "/api" || r.path == "/apis" || strings.HasPrefix(r.path, "/apis/") && strings.Count(r.path, "/") <= 3 || r.path == "/api/v1" || r.path == "/version":
			g = "discovery"
		default:
			g = "list " + r.path
		}
		a := groups[g]
		if a == nil {
			a = &agg{first: r.start}
			groups[g] = a
			order = append(order, g)
		}
		a.n++
		a.bytes += r.bytes
		end := r.end
		if end == 0 {
			end = total // stream still open
		}
		a.sum += end - r.start
		if end > a.end {
			a.end = end
		}
	}
	t.Logf("%-40s %5s %12s %10s %10s %10s", "stage", "reqs", "bytes", "startAt", "endAt", "sumDur")
	for _, g := range order {
		a := groups[g]
		t.Logf("%-40s %5d %12d %10s %10s %10s", g, a.n, a.bytes, ms(a.first), ms(a.end), ms(a.sum))
	}
	for _, r := range reqs {
		if strings.Contains(r.query, "limit=") || strings.Contains(r.query, "sendInitialEvents") {
			t.Logf("  %s %s?%s status=%d type=%q bytes=%d start=%s ttfb=%s end=%s",
				r.method, r.path, r.query, r.status, r.contentType, r.bytes, ms(r.start), ms(r.ttfb), ms(r.end))
		}
	}
}

// offline does one raw, unpaged LIST (served from the watch cache) in JSON
// and once in protobuf, then times decode, transform, store and row building
// on the JSON result.
func offline(t *testing.T, rc *rest.Config, tg target) {
	t.Helper()
	ctx := context.Background()
	gv := schema.GroupVersion{Group: tg.gvr.Group, Version: tg.gvr.Version}
	path := "/api/v1/" + tg.gvr.Resource
	if tg.gvr.Group != "" {
		path = "/apis/" + gv.String() + "/" + tg.gvr.Resource
	}
	hc, err := rest.HTTPClientFor(rc)
	require.NoError(t, err)
	get := func(accept string) ([]byte, time.Duration) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(rc.Host, "/")+path+"?resourceVersion=0", nil)
		require.NoError(t, err)
		req.Header.Set("Accept", accept)
		t0 := time.Now()
		resp, err := hc.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		b, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return b, time.Since(t0)
	}
	jb, jd := get("application/json")
	pb, pd := get("application/vnd.kubernetes.protobuf")
	t.Logf("raw LIST rv=0: json %d bytes in %s (%.1f MB/s); protobuf %d bytes in %s",
		len(jb), ms(jd), float64(len(jb))/1e6/jd.Seconds(), len(pb), ms(pd))

	t0 := time.Now()
	var list unstructured.UnstructuredList
	require.NoError(t, list.UnmarshalJSON(jb))
	jsonDecode := time.Since(t0)

	t0 = time.Now()
	codecs := scheme.Codecs.UniversalDeserializer()
	_, _, err = codecs.Decode(pb, nil, nil)
	require.NoError(t, err)
	pbDecode := time.Since(t0)

	t0 = time.Now()
	objs := make([]any, len(list.Items))
	for i := range list.Items {
		o, err := cache.StripTransform(&list.Items[i])
		require.NoError(t, err)
		objs[i] = o
	}
	transform := time.Since(t0)

	t0 = time.Now()
	store := toolscache.NewIndexer(toolscache.DeletionHandlingMetaNamespaceKeyFunc,
		toolscache.Indexers{toolscache.NamespaceIndex: toolscache.MetaNamespaceIndexFunc})
	for _, o := range objs {
		require.NoError(t, store.Add(o))
	}
	storeD := time.Since(t0)

	cols := resources.ColumnsFor(schema.GroupKind{Group: tg.gvr.Group, Kind: tg.kind}, nil)
	t0 = time.Now()
	rows := make([]stream.Row, 0, len(objs))
	for _, o := range store.List() {
		rows = append(rows, stream.BuildRow("c", o.(*unstructured.Unstructured), cols))
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Namespace != rows[j].Namespace {
			return rows[i].Namespace < rows[j].Namespace
		}
		return rows[i].Name < rows[j].Name
	})
	rowsD := time.Since(t0)
	t.Logf("offline stages for %d %s: json decode %s, protobuf decode %s, transform %s, store %s, hub rows+sort %s",
		len(objs), tg.gvr.Resource, ms(jsonDecode), ms(pbDecode), ms(transform), ms(storeD), ms(rowsD))
}

// countingConn counts bytes read off the TCP connection (TLS ciphertext),
// i.e. what actually crossed the network.
type countingConn struct {
	net.Conn
	n *atomic.Int64
}

func (c countingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// wireConfig returns a fresh (uncached-transport) rest.Config for ctxName
// whose dialer counts wire bytes into n.
func wireConfig(t *testing.T, ctxName string, n *atomic.Int64, protobuf, gzip bool) *rest.Config {
	t.Helper()
	clusters := cluster.NewManager(nil, cluster.DefaultSources(), nil, cluster.ManagerOptions{})
	defer clusters.Close()
	var cc cluster.Context
	ctxs, _ := cluster.LoadContexts(cluster.DefaultSources())
	for _, c := range ctxs {
		if c.Name == ctxName {
			cc = c
		}
	}
	require.NotEmpty(t, cc.Name)
	rc, err := cluster.RESTConfigFor(cc)
	require.NoError(t, err)
	d := &net.Dialer{Timeout: 10 * time.Second}
	rc.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := d.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return countingConn{c, n}, nil
	}
	rc.DisableCompression = !gzip
	if protobuf {
		rc.ContentType = "application/vnd.kubernetes.protobuf"
		rc.AcceptContentTypes = "application/vnd.kubernetes.protobuf,application/json"
	}
	rc.QPS, rc.Burst = 50, 100
	return rc
}

// TestWireFormats loads all pods once per transfer mode and reports wall
// time and wire bytes: LIST vs WatchList, JSON vs protobuf, gzip on/off.
// Six full pod loads; run sparingly.
func TestWireFormats(t *testing.T) {
	ctxName := os.Getenv("SPAR_LIVE_CONTEXT")
	if ctxName == "" {
		t.Skip("SPAR_LIVE_CONTEXT not set")
	}
	ctx := context.Background()
	type mode struct {
		name            string
		watchList       bool
		protobuf, gzip  bool
		limit           int64
		resourceVersion string
	}
	modes := []mode{
		{name: "LIST rv=0 json gzip", gzip: true, resourceVersion: "0"},
		{name: "LIST rv=0 json identity", resourceVersion: "0"},
		{name: "LIST rv=0 protobuf gzip", protobuf: true, gzip: true, resourceVersion: "0"},
		{name: "LIST limit=500 json gzip (paged)", gzip: true, limit: 500},
		{name: "WATCHLIST json (gzip requested)", watchList: true, gzip: true},
		{name: "WATCHLIST protobuf (gzip requested)", watchList: true, protobuf: true, gzip: true},
	}
	for _, md := range modes {
		var wire atomic.Int64
		rc := wireConfig(t, ctxName, &wire, md.protobuf, md.gzip)
		kube, err := kubernetes.NewForConfig(rc)
		require.NoError(t, err)
		// Warm the TCP+TLS connection so the dial is not measured.
		require.NoError(t, kube.Discovery().RESTClient().Get().AbsPath("/version").Do(ctx).Error())
		wire.Store(0)
		t0 := time.Now()
		items, pages := 0, 0
		if md.watchList {
			w, err := kube.CoreV1().Pods("").Watch(ctx, metav1.ListOptions{
				SendInitialEvents:    ptr.To(true),
				ResourceVersionMatch: metav1.ResourceVersionMatchNotOlderThan,
				AllowWatchBookmarks:  true,
			})
			require.NoError(t, err)
			for ev := range w.ResultChan() {
				if ev.Type == watch.Bookmark {
					if m, ok := ev.Object.(metav1.Object); ok && m.GetAnnotations()[metav1.InitialEventsAnnotationKey] == "true" {
						break
					}
					continue
				}
				items++
			}
			w.Stop()
		} else {
			opts := metav1.ListOptions{ResourceVersion: md.resourceVersion, Limit: md.limit}
			for {
				l, err := kube.CoreV1().Pods("").List(ctx, opts)
				require.NoError(t, err)
				pages++
				items += len(l.Items)
				if l.Continue == "" {
					break
				}
				opts.Continue = l.Continue
			}
		}
		d := time.Since(t0)
		t.Logf("%-38s items=%5d pages=%2d wire=%10d bytes  wall=%6s  wire-rate=%.1f MB/s",
			md.name, items, pages, wire.Load(), ms(d), float64(wire.Load())/1e6/d.Seconds())
	}
}
