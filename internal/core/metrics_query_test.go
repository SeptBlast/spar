package core

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/metrics"
)

// rangeProm is a direct-URL Prometheus answering every query with reply, and a
// "dev" cluster configured to use it.
func rangeProm(t *testing.T, reply func(w http.ResponseWriter, r *http.Request)) (*fixture, func() []url.Values) {
	t.Helper()
	var mu sync.Mutex
	var seen []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Query())
		mu.Unlock()
		reply(w, r)
	}))
	t.Cleanup(srv.Close)
	f := newFixture(t)
	setSource(t, f, "dev", config.MetricsSource{Mode: "url", URL: srv.URL})
	return f, func() []url.Values {
		mu.Lock()
		defer mu.Unlock()
		return append([]url.Values(nil), seen...)
	}
}

func matrix(w http.ResponseWriter, series ...string) {
	_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"matrix","result":[`+strings.Join(series, ",")+`]}}`)
}

func podQuery(rng string) MetricsQuery {
	return MetricsQuery{Cluster: "dev", Target: "pod", Namespace: "team-a", Name: "web-0", Panel: "cpu", Range: rng}
}

func TestQueryMetrics_RangesStepsAndUnits(t *testing.T) {
	f, requests := rangeProm(t, func(w http.ResponseWriter, _ *http.Request) { matrix(w) })
	for _, tc := range []struct {
		rng          string
		span, step   float64
		window, unit string
		panel        string
	}{
		{rng: "1h", span: 3600, step: 15, window: "2m", panel: "cpu", unit: "cores"},
		{rng: "6h", span: 6 * 3600, step: 90, window: "6m", panel: "network", unit: "bytes/s"},
		{rng: "24h", span: 24 * 3600, step: 360, window: "24m", panel: "cpu", unit: "cores"},
		{rng: "7d", span: 7 * 24 * 3600, step: 2520, window: "168m", panel: "cpu", unit: "cores"},
		{rng: "1h", span: 3600, step: 15, panel: "memory", unit: "bytes"},
		{rng: "1h", span: 3600, step: 15, panel: "filesystem", unit: "bytes"},
	} {
		q := podQuery(tc.rng)
		q.Panel = tc.panel
		got, err := f.core.QueryMetrics(context.Background(), q)
		require.NoError(t, err)
		assert.Equal(t, MetricsSeries{Unit: tc.unit, Series: got.Series}, got)
		assert.Empty(t, got.Series)
		all := requests()
		sent := all[len(all)-1]
		start, err := strconv.ParseFloat(sent.Get("start"), 64)
		require.NoError(t, err)
		end, err := strconv.ParseFloat(sent.Get("end"), 64)
		require.NoError(t, err)
		assert.InDelta(t, tc.span, end-start, 0.001, tc.rng)
		// Both ends lie on the step, so successive polls ask for the same instants.
		assert.Zero(t, int64(start)%int64(tc.step), tc.rng)
		assert.Zero(t, int64(end)%int64(tc.step), tc.rng)
		assert.InDelta(t, float64(time.Now().Unix()), end, tc.step+1, tc.rng)
		assert.Equal(t, strconv.FormatFloat(tc.step, 'f', -1, 64), sent.Get("step"), tc.rng)
		assert.Contains(t, sent.Get("query"), `namespace="team-a",pod="web-0"`)
		if tc.window != "" {
			assert.Contains(t, sent.Get("query"), "["+tc.window+"]", tc.rng)
		}
	}
}

// Review Focus 4: a pod that lived for part of the range has gaps, not zeros,
// on the whole step grid.
func TestQueryMetrics_FillsStepGridWithGaps(t *testing.T) {
	var at [2]float64
	f, _ := rangeProm(t, func(w http.ResponseWriter, r *http.Request) {
		start, _ := strconv.ParseFloat(r.URL.Query().Get("start"), 64)
		at = [2]float64{start + 30, start + 60}
		matrix(w, fmt.Sprintf(`{"metric":{"container":"app"},"values":[[%f,"0.5"],[%f,"0"]]}`, at[0], at[1]))
	})
	got, err := f.core.QueryMetrics(context.Background(), podQuery("1h"))
	require.NoError(t, err)
	require.Len(t, got.Series, 1)
	assert.Equal(t, map[string]string{"container": "app"}, got.Series[0].Labels)
	points := got.Series[0].Points
	require.Len(t, points, 241)
	for i, p := range points {
		assert.Equal(t, points[0].T+int64(i)*15000, p.T)
		switch i {
		case 2:
			require.NotNil(t, p.V)
			assert.InDelta(t, 0.5, *p.V, 0)
		case 4:
			require.NotNil(t, p.V, "a measured zero is not a gap")
			assert.Zero(t, *p.V)
		default:
			assert.Nil(t, p.V, "point %d", i)
		}
	}
}

// Review Focus 3.
func TestQueryMetrics_Limits(t *testing.T) {
	ctx := context.Background()
	t.Run("too much data", func(t *testing.T) {
		f, _ := rangeProm(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(make([]byte, 9<<20))
		})
		_, err := f.core.QueryMetrics(ctx, podQuery("1h"))
		require.Error(t, err)
		assert.Equal(t, apierr.Invalid, apierr.As(err).Code)
		assert.Contains(t, apierr.As(err).Message, "too much data")
	})
	t.Run("timeout", func(t *testing.T) {
		f, _ := rangeProm(t, func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(16 * time.Second):
				matrix(w)
			}
		})
		_, err := f.core.QueryMetrics(ctx, podQuery("1h"))
		require.Error(t, err)
		assert.Equal(t, apierr.Unreachable, apierr.As(err).Code)
		assert.Equal(t, "Prometheus timed out", apierr.As(err).Message)
	})
	t.Run("too many series", func(t *testing.T) {
		series := make([]string, 51)
		for i := range series {
			series[i] = fmt.Sprintf(`{"metric":{"container":"c%d"},"values":[]}`, i)
		}
		f, _ := rangeProm(t, func(w http.ResponseWriter, _ *http.Request) { matrix(w, series...) })
		got, err := f.core.QueryMetrics(ctx, podQuery("1h"))
		require.NoError(t, err)
		assert.Len(t, got.Series, 50)
		assert.True(t, got.Truncated)
	})
}

func TestQueryMetrics_InvalidQueriesContactNothing(t *testing.T) {
	f, requests := rangeProm(t, func(w http.ResponseWriter, _ *http.Request) { matrix(w) })
	for name, change := range map[string]func(*MetricsQuery){
		"unknown range":     func(q *MetricsQuery) { q.Range = "30d" },
		"no range":          func(q *MetricsQuery) { q.Range = "" },
		"unknown panel":     func(q *MetricsQuery) { q.Panel = "up" },
		"unknown target":    func(q *MetricsQuery) { q.Target = "service" },
		"no name":           func(q *MetricsQuery) { q.Name = "" },
		"pod without ns":    func(q *MetricsQuery) { q.Namespace = "" },
		"container unnamed": func(q *MetricsQuery) { q.Target = "container" },
		"container network": func(q *MetricsQuery) { q.Target, q.Container, q.Panel = "container", "app", "network" },
	} {
		q := podQuery("1h")
		change(&q)
		_, err := f.core.QueryMetrics(context.Background(), q)
		require.Error(t, err, name)
		assert.Equal(t, apierr.Invalid, apierr.As(err).Code, name)
	}
	assert.Empty(t, requests())

	seedKube(t, f, node("n1", "10.0.0.7"))
	_, err := f.core.QueryMetrics(context.Background(), nodeQuery("cpu"))
	require.NoError(t, err, "a node needs no namespace")
}

func TestQueryMetrics_NoSourceReportsItsProblem(t *testing.T) {
	f := newFixture(t)
	setSource(t, f, "dev", config.MetricsSource{Mode: "off"})
	_, err := f.core.QueryMetrics(context.Background(), podQuery("1h"))
	require.Error(t, err)
	assert.Equal(t, apierr.NotFound, apierr.As(err).Code)
	assert.Equal(t, "Metrics are turned off for this cluster", apierr.As(err).Message)
}

func TestQueryMetrics_NeverDials(t *testing.T) {
	f := newFixtureWith(t, false)
	_, err := f.core.QueryMetrics(context.Background(), podQuery("1h"))
	require.Error(t, err)
	assert.Equal(t, apierr.Unreachable, apierr.As(err).Code)
	_, ok := f.core.clusters.Get("dev")
	assert.False(t, ok, "the cluster was connected")
}

func nodeQuery(panel string) MetricsQuery {
	return MetricsQuery{Cluster: "dev", Target: "node", Name: "n1", Panel: panel, Range: "1h"}
}

func node(name string, internal ...string) *corev1.Node {
	n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
	n.Status.Addresses = []corev1.NodeAddress{{Type: corev1.NodeExternalIP, Address: "203.0.113.9"}}
	for _, ip := range internal {
		n.Status.Addresses = append(n.Status.Addresses, corev1.NodeAddress{Type: corev1.NodeInternalIP, Address: ip})
	}
	return n
}

// kubeletProm answers the node label probe (an instant query) by labelled, and
// a range query with one series when data says so.
func kubeletProm(t *testing.T, labelled bool, data func(promql string) bool) (*fixture, func() []url.Values) {
	t.Helper()
	return rangeProm(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/query":
			result := ""
			if labelled {
				result = `{"metric":{},"value":[1,"12"]}`
			}
			_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[`+result+`]}}`)
		case data(r.URL.Query().Get("query")):
			matrix(w, fmt.Sprintf(`{"metric":{},"values":[[%s,"1"]]}`, r.URL.Query().Get("start")))
		default:
			matrix(w)
		}
	})
}

// probesAndRanges splits what was sent into the probes and the range queries.
func probesAndRanges(sent []url.Values) (probes, ranges []string) {
	for _, v := range sent {
		if v.Has("step") {
			ranges = append(ranges, v.Get("query"))
		} else {
			probes = append(probes, v.Get("query"))
		}
	}
	return probes, ranges
}

func TestQueryMetrics_NodeFromItsCgroup(t *testing.T) {
	f, requests := kubeletProm(t, true, func(string) bool { return true })
	for _, panel := range []string{"cpu", "memory", "cpu"} {
		got, err := f.core.QueryMetrics(context.Background(), nodeQuery(panel))
		require.NoError(t, err)
		assert.Equal(t, "node", got.Basis)
		assert.Len(t, got.Series, 1)
	}
	probes, ranges := probesAndRanges(requests())
	assert.Equal(t, []string{`count(container_memory_working_set_bytes{node="n1"})`}, probes, "probed once")
	require.Len(t, ranges, 3)
	assert.Contains(t, ranges[0], `{id="/",node="n1"}`)

	pod, err := f.core.QueryMetrics(context.Background(), podQuery("1h"))
	require.NoError(t, err)
	assert.Empty(t, pod.Basis)

	// Another source is another Prometheus: it is probed again.
	src := f.core.tags("dev").MetricsSource()
	src.Tenant = "other"
	setSource(t, f, "dev", src)
	_, err = f.core.QueryMetrics(context.Background(), nodeQuery("cpu"))
	require.NoError(t, err)
	probes, _ = probesAndRanges(requests())
	assert.Len(t, probes, 2)
}

func TestQueryMetrics_NodeFallsBackToItsContainers(t *testing.T) {
	f, requests := kubeletProm(t, true, func(promql string) bool { return !strings.Contains(promql, `id="/"`) })
	got, err := f.core.QueryMetrics(context.Background(), nodeQuery("cpu"))
	require.NoError(t, err)
	assert.Equal(t, "containers", got.Basis)
	require.Len(t, got.Series, 1)
	assert.Len(t, got.Series[0].Points, 241)
	_, ranges := probesAndRanges(requests())
	require.Len(t, ranges, 2)
	assert.Contains(t, ranges[0], `id="/"`)
	assert.Equal(t, `sum(rate(container_cpu_usage_seconds_total{node="n1",container!="",container!="POD"}[2m]))`, ranges[1])

	f, _ = kubeletProm(t, true, func(string) bool { return false })
	got, err = f.core.QueryMetrics(context.Background(), nodeQuery("cpu"))
	require.NoError(t, err)
	assert.Empty(t, got.Series)
	assert.Empty(t, got.Basis, "no data has no basis")
}

// Host-network pods each report the node's own traffic, so their sum would be
// several times too high: the network chart is not summed from containers.
func TestQueryMetrics_NodeNetworkNeedsTheNodesCgroup(t *testing.T) {
	f, requests := kubeletProm(t, true, func(promql string) bool { return !strings.Contains(promql, `id="/"`) })
	got, err := f.core.QueryMetrics(context.Background(), nodeQuery("network"))
	require.NoError(t, err)
	assert.Equal(t, MetricsSeries{
		Unit:   "bytes/s",
		Series: []metrics.Series{},
		Basis:  "containers",
		Note:   "Node network needs the node's own cgroup series, which this Prometheus does not collect.",
	}, got)
	_, ranges := probesAndRanges(requests())
	require.Len(t, ranges, 1, "the containers are not asked")
	assert.Contains(t, ranges[0], `id="/"`)

	f, _ = kubeletProm(t, true, func(string) bool { return true })
	got, err = f.core.QueryMetrics(context.Background(), nodeQuery("network"))
	require.NoError(t, err)
	assert.Equal(t, "node", got.Basis)
	assert.Empty(t, got.Note)
	assert.Len(t, got.Series, 1)
}

func TestQueryMetrics_NodeWithoutANodeLabel(t *testing.T) {
	f, requests := kubeletProm(t, false, func(string) bool { return true })
	seedKube(t, f, node("n1", "10.0.0.7", "fd00::7"), node("bare"))
	for range 2 {
		_, err := f.core.QueryMetrics(context.Background(), nodeQuery("memory"))
		require.NoError(t, err)
	}
	probes, ranges := probesAndRanges(requests())
	assert.Len(t, probes, 1, "an unlabelled source is not probed on every query")
	require.Len(t, ranges, 2)
	assert.Equal(t, `sum(container_memory_working_set_bytes{id="/",instance=~"(?:n1|(?:10\\.0\\.0\\.7|\\[fd00::7\\]):10250)"})`, ranges[0])

	assert.Equal(t, 1, nodeGets(f), "one read of the node for the panels of a poll")

	q := nodeQuery("memory")
	q.Name = "bare"
	_, err := f.core.QueryMetrics(context.Background(), q)
	require.NoError(t, err, "its name may still be the instance")
	_, ranges = probesAndRanges(requests())
	assert.Contains(t, ranges[2], `instance=~"bare"`)
}

func nodeGets(f *fixture) int {
	n := 0
	for _, a := range f.clusters["dev"].kube.Actions() {
		if a.GetVerb() == "get" && a.GetResource().Resource == "nodes" {
			n++
		}
	}
	return n
}

var instanceMatcher = regexp.MustCompile(`instance=~("(?:[^"\\]|\\.)*")`)

// Prometheus's own node discovery (the prometheus chart's cAdvisor job) adds no
// node label and leaves instance as the node's name.
func TestQueryMetrics_NodeByInstanceName(t *testing.T) {
	f, _ := kubeletProm(t, false, func(promql string) bool {
		m := instanceMatcher.FindStringSubmatch(promql)
		if m == nil {
			return false
		}
		expr, err := strconv.Unquote(m[1])
		return err == nil && regexp.MustCompile("^(?:"+expr+")$").MatchString("n1")
	})
	seedKube(t, f, node("n1", "10.0.0.7"))
	for _, panel := range []string{"cpu", "network"} {
		got, err := f.core.QueryMetrics(context.Background(), nodeQuery(panel))
		require.NoError(t, err)
		assert.Equal(t, "node", got.Basis, panel)
		assert.Len(t, got.Series, 1, panel)
		assert.Empty(t, got.Note, panel)
	}
}

// The panels of a node's detail arrive together: they share one probe, and its
// failure.
func TestQueryMetrics_ConcurrentPanelsShareTheProbe(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusInternalServerError} {
		var probes atomic.Int32
		f, _ := rangeProm(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/query" {
				probes.Add(1)
				time.Sleep(300 * time.Millisecond)
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
				return
			}
			matrix(w)
		})
		seedKube(t, f, node("n1", "10.0.0.7"))
		errs := make([]error, 4)
		var wg sync.WaitGroup
		for i, panel := range []string{"cpu", "memory", "network", "filesystem"} {
			wg.Go(func() { _, errs[i] = f.core.QueryMetrics(context.Background(), nodeQuery(panel)) })
		}
		wg.Wait()
		assert.EqualValues(t, 1, probes.Load(), "status %d", status)
		for _, err := range errs {
			if status == http.StatusOK {
				assert.NoError(t, err)
			} else {
				require.Error(t, err)
				assert.Equal(t, apierr.Unreachable, apierr.As(err).Code)
			}
		}
		if status != http.StatusOK {
			_, err := f.core.QueryMetrics(context.Background(), nodeQuery("cpu"))
			require.Error(t, err)
			assert.EqualValues(t, 2, probes.Load(), "a failure is not remembered")
		}
	}
}

// A Prometheus without the root cgroup is not asked for it on every poll.
func TestQueryMetrics_RemembersTheContainersBasis(t *testing.T) {
	var rooted atomic.Bool
	f, requests := kubeletProm(t, true, func(promql string) bool {
		return rooted.Load() || !strings.Contains(promql, `id="/"`)
	})
	query := func(panel string) MetricsSeries {
		t.Helper()
		got, err := f.core.QueryMetrics(context.Background(), nodeQuery(panel))
		require.NoError(t, err)
		return got
	}
	ranges := func() int { _, r := probesAndRanges(requests()); return len(r) }

	query("cpu")
	require.Equal(t, 2, ranges())
	assert.Equal(t, "containers", query("cpu").Basis)
	assert.Equal(t, 3, ranges(), "the root cgroup is not asked again")
	assert.NotEmpty(t, query("network").Note)
	assert.Equal(t, 3, ranges())

	rooted.Store(true)
	seen := f.core.metricsSources["dev"].nodes["n1"]
	for panel, at := range seen.containersAt {
		seen.containersAt[panel] = at.Add(-metricsBasisTTL)
	}
	assert.Equal(t, "node", query("cpu").Basis, "asked again after a while")
}

func TestQueryMetrics_ReconnectForgetsWhatWasLearnt(t *testing.T) {
	f, requests := kubeletProm(t, true, func(string) bool { return true })
	ctx := context.Background()
	probes := func() int {
		t.Helper()
		_, err := f.core.QueryMetrics(ctx, nodeQuery("cpu"))
		require.NoError(t, err)
		p, _ := probesAndRanges(requests())
		return len(p)
	}
	require.Equal(t, 1, probes())
	require.NoError(t, f.core.DisconnectCluster(ctx, "dev"))
	assert.Empty(t, f.core.metricsSources, "dropped with the connection")
	require.NoError(t, f.core.ConnectCluster(ctx, "dev"))
	assert.Equal(t, 2, probes())

	// One left behind by an older connection is not believed either.
	f.core.metricsSources["dev"].conn = &cluster.Conn{}
	assert.Equal(t, 3, probes())
}

func TestOnGrid_RoundsToTheNearestStep(t *testing.T) {
	v := func(f float64) *float64 { return &f }
	got := onGrid([]metrics.Point{
		{T: 993, V: v(1)},  // just before the start
		{T: 1014, V: v(2)}, // just before the second step
		{T: 1036, V: v(3)}, // just after the third
		{T: 980, V: v(4)},  // more than half a step early
		{T: 1053, V: v(5)}, // past the end
	}, 1000, 15, 3)
	assert.Equal(t, []metrics.Point{{T: 1000, V: v(1)}, {T: 1015, V: v(2)}, {T: 1030, V: v(3)}}, got)
}

// Root filesystem series can be missing on their own (ZFS has no /dev/ device):
// the other panels still read the node's cgroup.
func TestQueryMetrics_BasisIsPerPanel(t *testing.T) {
	f, requests := kubeletProm(t, true, func(promql string) bool {
		return !strings.Contains(promql, "container_fs_usage_bytes") || !strings.Contains(promql, `id="/"`)
	})
	for _, panel := range []string{"filesystem", "cpu", "memory", "network", "filesystem"} {
		got, err := f.core.QueryMetrics(context.Background(), nodeQuery(panel))
		require.NoError(t, err)
		want := "node"
		if panel == "filesystem" {
			want = "containers"
		}
		assert.Equal(t, want, got.Basis, panel)
		assert.Empty(t, got.Note, panel)
	}
	_, ranges := probesAndRanges(requests())
	assert.Len(t, ranges, 6, "only the filesystem panel skips its root query")
}

// Network has no fallback of its own to remember: it follows the CPU panel.
func TestQueryMetrics_NetworkFollowsTheCPUBasis(t *testing.T) {
	f, requests := kubeletProm(t, true, func(promql string) bool { return !strings.Contains(promql, `id="/"`) })
	for _, panel := range []string{"memory", "network", "cpu", "network"} {
		_, err := f.core.QueryMetrics(context.Background(), nodeQuery(panel))
		require.NoError(t, err)
	}
	_, ranges := probesAndRanges(requests())
	assert.Len(t, ranges, 5, "memory 2, network 1, cpu 2, then network asks nothing")
}

// A caller that gives up does not take the callers waiting on its fetch with it.
func TestFlight_WaiterOutlivesTheFirstCaller(t *testing.T) {
	var f flight[int]
	first, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	firstDone := make(chan error, 1)
	go func() {
		_, err := f.get(first, func() (int, time.Duration, error) {
			close(started)
			<-first.Done()
			return 0, 0, first.Err()
		})
		firstDone <- err
	}()
	<-started
	time.AfterFunc(100*time.Millisecond, cancel)
	got, err := f.get(context.Background(), func() (int, time.Duration, error) { return 7, time.Minute, nil })
	require.NoError(t, err)
	assert.Equal(t, 7, got)
	assert.ErrorIs(t, <-firstDone, context.Canceled)
}

// The Node read behind an instance matcher fails as every cluster read does,
// and a failure is not kept for the addresses' lifetime.
func TestQueryMetrics_NodeReadFailure(t *testing.T) {
	f, _ := kubeletProm(t, false, func(string) bool { return true })
	seedKube(t, f, node("n1", "10.0.0.7"))
	var refused atomic.Bool
	refused.Store(true)
	f.clusters["dev"].kube.PrependReactor("get", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
		if refused.Load() {
			return true, nil, forbidden("nodes")
		}
		return false, nil, nil
	})
	_, err := f.core.QueryMetrics(context.Background(), nodeQuery("cpu"))
	require.Error(t, err)
	var mapped *apierr.Error
	require.ErrorAs(t, err, &mapped)
	assert.Equal(t, apierr.Forbidden, mapped.Code)

	refused.Store(false)
	_, err = f.core.QueryMetrics(context.Background(), nodeQuery("cpu"))
	require.NoError(t, err)
}
