package core

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/metrics"
)

type dcgmVector []struct {
	Metric map[string]string `json:"metric"`
	Value  [2]any            `json:"value"`
}

func fixtureJSON(t *testing.T, name string, into any) {
	t.Helper()
	b, err := os.ReadFile("../metrics/testdata/" + name)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, into))
}

// dcgmQuery names what a query sent to the fake Prometheus asks for.
func dcgmQuery(q string) string {
	switch {
	case strings.HasPrefix(q, "count("):
		return "detect"
	case strings.Contains(q, "changes("):
		return "xids24h"
	case strings.Contains(q, "GPU_UTIL") && strings.Contains(q, "GPU_TEMP"):
		return "identity"
	}
	for _, m := range []struct{ in, name string }{
		{"GPU_UTIL", "util"}, {"FB_USED", "fbUsed"}, {"FB_FREE", "fbFree"},
		{"GPU_TEMP", "temp"}, {"POWER", "power"}, {"XID", "xid"},
	} {
		if strings.Contains(q, m.in) {
			return m.name
		}
	}
	return ""
}

// dcgmProm is a Prometheus holding the DCGM exporter's series: instant answers
// an instant query by dcgmQuery's name; a range query has no series.
func dcgmProm(t *testing.T, instant func(name string) dcgmVector) (*fixture, func() []url.Values) {
	t.Helper()
	return rangeProm(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query" {
			matrix(w)
			return
		}
		name := dcgmQuery(r.URL.Query().Get("query"))
		result := instant(name)
		if name == "detect" {
			result = nil
			if n := len(instant("temp")); n > 0 {
				result = dcgmVector{{Metric: map[string]string{}, Value: [2]any{1, fmt.Sprint(n)}}}
			}
		}
		if result == nil {
			result = dcgmVector{}
		}
		b, _ := json.Marshal(result)
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":`+string(b)+`}}`)
	})
}

// labelled serves the same series labels for every field, with value 1.
func labelled(t *testing.T, fixtureName string) (*fixture, func() []url.Values) {
	t.Helper()
	var labels []map[string]string
	fixtureJSON(t, fixtureName, &labels)
	var v dcgmVector
	for _, l := range labels {
		v = append(v, dcgmVector{{Metric: l, Value: [2]any{1, "1"}}}...)
	}
	f, requests := dcgmProm(t, func(string) dcgmVector { return v })
	seedKube(t, f, node("node-a", "10.0.0.7"), node("node-b", "10.0.0.8"))
	return f, requests
}

func num(v float64) *float64 { return &v }

func TestGPUMetrics_Joins(t *testing.T) {
	var fields map[string]dcgmVector
	fixtureJSON(t, "dcgm_joins.json", &fields)
	f, requests := dcgmProm(t, func(name string) dcgmVector {
		if name == "identity" {
			return fields["temp"]
		}
		return fields[name]
	})
	seedKube(t, f, node("node-a"), node("node-b"))

	xidReads := func() (n int) {
		for _, r := range requests() {
			if strings.Contains(r.Get("query"), "[24h:1m]") {
				n++
			}
		}
		return n
	}
	got, err := f.core.GPUMetrics(context.Background(), "dev", "")
	require.NoError(t, err)
	assert.True(t, got.DCGM)
	assert.True(t, got.PodMapping)
	require.Len(t, got.GPUs, 16)
	assert.Equal(t, GPUStat{
		Node: "node-a", Index: "0", UUID: "GPU-10", Model: "NVIDIA H100", Namespace: "ml", Pod: "train-1",
		Util: num(10), FBUsedMiB: num(1000), FBFreeMiB: num(2000), TempC: num(40), PowerW: num(100),
		LastXID: num(0),
	}, got.GPUs[0])
	assert.Zero(t, xidReads(), "the whole cluster is not asked for 24h of XIDs")

	one, err := f.core.GPUMetrics(context.Background(), "dev", "node-b")
	require.NoError(t, err)
	require.Len(t, one.GPUs, 8)
	assert.Equal(t, GPUStat{
		Node: "node-b", Index: "3", UUID: "GPU-23", Model: "NVIDIA H100",
		Util: num(23), FBUsedMiB: num(1003), FBFreeMiB: num(2003), TempC: num(43), PowerW: num(103),
		LastXID: num(79), XIDs24h: num(2),
	}, one.GPUs[3])
	assert.Equal(t, 1, xidReads())
}

// A field the exporter does not collect is unknown, never zero.
func TestGPUMetrics_MissingFieldIsNull(t *testing.T) {
	f, _ := dcgmProm(t, func(name string) dcgmVector {
		if name != "temp" && name != "identity" {
			return nil
		}
		return dcgmVector{{Metric: map[string]string{"gpu": "0", "Hostname": "node-a"}, Value: [2]any{1, "50"}}}
	})
	seedKube(t, f, node("node-a"))
	got, err := f.core.GPUMetrics(context.Background(), "dev", "")
	require.NoError(t, err)
	assert.Equal(t, []GPUStat{{Node: "node-a", Index: "0", TempC: num(50)}}, got.GPUs)
}

// MIG instances of one GPU stay apart.
func TestGPUMetrics_MIGInstances(t *testing.T) {
	f, _ := dcgmProm(t, func(name string) dcgmVector {
		var v dcgmVector
		for _, i := range []string{"1", "2"} {
			v = append(v, dcgmVector{{Metric: map[string]string{"gpu": "0", "GPU_I_ID": i, "Hostname": "node-a"}, Value: [2]any{1, i}}}...)
		}
		return v
	})
	seedKube(t, f, node("node-a"))
	got, err := f.core.GPUMetrics(context.Background(), "dev", "")
	require.NoError(t, err)
	require.Len(t, got.GPUs, 2)
	assert.Equal(t, "1", got.GPUs[0].Instance)
	assert.Equal(t, num(2), got.GPUs[1].FBUsedMiB)
}

// Review Focus 5.
func TestGPUMetrics_LabelVariants(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{
		"hostname_node_name", "lowercase_hostname_exported", "hostname_pod_name_node_label",
		"hostname_pod_name_kubernetes_node", "instance_address", "instance_node_name",
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := labelled(t, "dcgm_"+name+".json")
			got, err := f.core.GPUMetrics(ctx, "dev", "node-a")
			require.NoError(t, err)
			require.Len(t, got.GPUs, 1)
			g := got.GPUs[0]
			assert.Equal(t, []string{"node-a", "ml", "train-0"}, []string{g.Node, g.Namespace, g.Pod})
			assert.True(t, got.PodMapping)
			other, err := f.core.GPUMetrics(ctx, "dev", "node-b")
			require.NoError(t, err)
			assert.Empty(t, other.GPUs)
		})
	}
	t.Run("no variant identifies the node", func(t *testing.T) {
		f, _ := labelled(t, "dcgm_unidentified.json")
		got, err := f.core.GPUMetrics(ctx, "dev", "")
		require.NoError(t, err)
		require.Len(t, got.GPUs, 1)
		assert.Empty(t, got.GPUs[0].Node)
	})
	t.Run("no pod labels, and the scrape target's pod is not a workload", func(t *testing.T) {
		f, _ := labelled(t, "dcgm_no_pod_labels.json")
		got, err := f.core.GPUMetrics(ctx, "dev", "node-a")
		require.NoError(t, err)
		require.Len(t, got.GPUs, 2)
		assert.False(t, got.PodMapping)
		for _, g := range got.GPUs {
			assert.Empty(t, g.Pod)
		}
	})
	t.Run("Nodes may not be listed", func(t *testing.T) {
		f, _ := labelled(t, "dcgm_hostname_pod_name_node_label.json")
		f.clusters["dev"].kube.PrependReactor("list", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(nodeMetricsGVR.GroupResource(), "", nil)
		})
		got, err := f.core.GPUMetrics(ctx, "dev", "node-a")
		require.NoError(t, err)
		require.Len(t, got.GPUs, 1)
	})
}

func TestGPUMetrics_WithoutDCGM(t *testing.T) {
	f, requests := dcgmProm(t, func(string) dcgmVector { return nil })
	for range 2 {
		got, err := f.core.GPUMetrics(context.Background(), "dev", "")
		require.NoError(t, err)
		assert.Equal(t, GPUMetricsResult{GPUs: []GPUStat{}}, got)
	}
	assert.Len(t, requests(), 1, "the absence is remembered for a while")
}

func TestGPUMetrics_Errors(t *testing.T) {
	ctx := context.Background()
	t.Run("no source", func(t *testing.T) {
		f := newFixture(t)
		setSource(t, f, "dev", config.MetricsSource{Mode: "off"})
		_, err := f.core.GPUMetrics(ctx, "dev", "")
		assert.Equal(t, apierr.NotFound, apierr.As(err).Code)
		assert.Equal(t, "Metrics are turned off for this cluster", apierr.As(err).Message)
	})
	t.Run("never dials", func(t *testing.T) {
		f := newFixtureWith(t, false)
		_, err := f.core.GPUMetrics(ctx, "dev", "")
		assert.Equal(t, apierr.Unreachable, apierr.As(err).Code)
	})
	// Review Focus 1.
	for _, status := range []int{401, 403} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			f, _ := rangeProm(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
			_, err := f.core.GPUMetrics(ctx, "dev", "")
			assert.Equal(t, apierr.Forbidden, apierr.As(err).Code)
			assert.Equal(t, "Prometheus rejected the credentials", apierr.As(err).Message)
			assert.NotEqual(t, cluster.AuthExpired, stateOf(f, "dev"))
		})
	}
	t.Run("a failing field fails the read", func(t *testing.T) {
		f, _ := rangeProm(t, func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Query().Get("query"), "POWER") {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"1"]}]}}`)
		})
		seedKube(t, f, node("node-a"))
		_, err := f.core.GPUMetrics(ctx, "dev", "node-a")
		assert.Equal(t, apierr.Unreachable, apierr.As(err).Code)
	})
}

// The 24h count is extra: without it the GPUs are still shown.
func TestGPUMetrics_XIDCountAlone(t *testing.T) {
	f, _ := rangeProm(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Query().Get("query"), "[24h:1m]") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"gpu":"0","UUID":"G","Hostname":"node-a"},"value":[1,"5"]}]}}`)
	})
	seedKube(t, f, node("node-a"))
	got, err := f.core.GPUMetrics(context.Background(), "dev", "node-a")
	require.NoError(t, err)
	require.Len(t, got.GPUs, 1)
	assert.Equal(t, num(5), got.GPUs[0].Util)
	assert.Nil(t, got.GPUs[0].XIDs24h)

	// An expired cluster credential is not a missing count.
	source := f.core.metricsSources["dev"]
	source.client = expiredOnXIDCount{source.client}
	_, err = f.core.GPUMetrics(context.Background(), "dev", "node-a")
	assert.Equal(t, apierr.AuthExpired, apierr.As(err).Code)
}

type expiredOnXIDCount struct{ metrics.Client }

func (c expiredOnXIDCount) Instant(ctx context.Context, q string) (metrics.Result, error) {
	if q == metrics.GPUXIDChangesPromQL {
		return metrics.Result{}, apierr.New(apierr.AuthExpired, "token expired")
	}
	return c.Client.Instant(ctx, q)
}

// gpus serves the given series labels for every field, with value 1.
func gpus(t *testing.T, labels ...map[string]string) *fixture {
	t.Helper()
	var v dcgmVector
	for _, l := range labels {
		v = append(v, dcgmVector{{Metric: l, Value: [2]any{1, "1"}}}...)
	}
	f, _ := dcgmProm(t, func(string) dcgmVector { return v })
	seedKube(t, f, node("node-a", "10.0.0.7"))
	return f
}

func TestGPUMetrics_Workloads(t *testing.T) {
	ctx := context.Background()
	// A Helm fullnameOverride names the exporter's pods, and without
	// honorLabels its idle GPUs carry the scrape target's pod.
	t.Run("fullnameOverride", func(t *testing.T) {
		var labels []map[string]string
		fixtureJSON(t, "dcgm_fullname_override.json", &labels)
		got, err := gpus(t, labels...).core.GPUMetrics(ctx, "dev", "")
		require.NoError(t, err)
		require.Len(t, got.GPUs, 2)
		assert.Equal(t, "train-0", got.GPUs[0].Pod)
		assert.Empty(t, got.GPUs[1].Pod)
	})
	for name, labels := range map[string]map[string]string{
		"the chart's container, mapping off":    {"namespace": "gpu", "pod": "gpu-metrics-x7", "container": "exporter", "Hostname": "node-a"},
		"the operator's container, mapping off": {"namespace": "gpu", "pod": "gpu-metrics-x7", "container": "nvidia-dcgm-exporter", "Hostname": "node-a"},
		"pod named as Hostname":                 {"namespace": "gpu", "pod": "gpu-metrics-x7", "Hostname": "gpu-metrics-x7", "node": "node-a"},
		"pod named as hostname":                 {"namespace": "gpu", "pod": "gpu-metrics-x7", "hostname": "gpu-metrics-x7", "node": "node-a"},
	} {
		t.Run(name, func(t *testing.T) {
			labels["gpu"] = "0"
			got, err := gpus(t, labels).core.GPUMetrics(ctx, "dev", "")
			require.NoError(t, err)
			require.Len(t, got.GPUs, 1)
			assert.Empty(t, got.GPUs[0].Pod)
			assert.False(t, got.PodMapping)
		})
	}
}

// A GPU shared by pods: the device's free memory is not one pod's.
func TestGPUMetrics_SharedGPU(t *testing.T) {
	base := func(pod string) map[string]string {
		l := map[string]string{"gpu": "0", "UUID": "G", "Hostname": "node-a"}
		if pod != "" {
			l["namespace"], l["pod"] = "ml", pod
		}
		return l
	}
	got, err := gpus(t, base(""), base("a"), base("b")).core.GPUMetrics(context.Background(), "dev", "")
	require.NoError(t, err)
	require.Len(t, got.GPUs, 3)
	assert.NotNil(t, got.GPUs[0].FBFreeMiB, "the device's row keeps its total")
	for _, g := range got.GPUs[1:] {
		assert.Nil(t, g.FBFreeMiB, g.Pod)
		assert.NotNil(t, g.FBUsedMiB, g.Pod)
	}
}

// The 24h counts are joined by UUID and MIG instance, and by nothing else.
func TestGPUMetrics_XIDCountKeys(t *testing.T) {
	read := func(t *testing.T, series []map[string]string, counts dcgmVector) []GPUStat {
		t.Helper()
		var v dcgmVector
		for _, l := range series {
			v = append(v, dcgmVector{{Metric: l, Value: [2]any{1, "1"}}}...)
		}
		f, _ := dcgmProm(t, func(name string) dcgmVector {
			if name == "xids24h" {
				return counts
			}
			return v
		})
		seedKube(t, f, node("node-a"))
		got, err := f.core.GPUMetrics(context.Background(), "dev", "node-a")
		require.NoError(t, err)
		require.Len(t, got.GPUs, len(series))
		return got.GPUs
	}
	count := func(labels map[string]string, v string) dcgmVector {
		return dcgmVector{{Metric: labels, Value: [2]any{1, v}}}
	}
	t.Run("no UUID", func(t *testing.T) {
		got := read(t, []map[string]string{{"gpu": "0", "Hostname": "node-a"}, {"gpu": "1", "Hostname": "node-a"}},
			count(map[string]string{}, "4"))
		assert.Nil(t, got[0].XIDs24h)
		assert.Nil(t, got[1].XIDs24h)
	})
	t.Run("MIG instances", func(t *testing.T) {
		mig := func(i string) map[string]string {
			return map[string]string{"gpu": "0", "UUID": "G", "GPU_I_ID": i, "Hostname": "node-a"}
		}
		got := read(t, []map[string]string{mig("1"), mig("2")}, append(count(mig("1"), "3"), count(mig("2"), "5")...))
		assert.Equal(t, num(3), got[0].XIDs24h)
		assert.Equal(t, num(5), got[1].XIDs24h)
	})
}

// GPUs of nodes nothing names stay apart, and a bare IP is not a node when the
// Nodes may not be listed.
func TestGPUMetrics_UnidentifiedNodes(t *testing.T) {
	f := gpus(t,
		map[string]string{"gpu": "0", "UUID": "A", "instance": "10.244.0.1:9400"},
		map[string]string{"gpu": "0", "UUID": "B", "instance": "10.244.0.2:9400"},
	)
	f.clusters["dev"].kube.PrependReactor("list", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(nodeMetricsGVR.GroupResource(), "", nil)
	})
	got, err := f.core.GPUMetrics(context.Background(), "dev", "")
	require.NoError(t, err)
	require.Len(t, got.GPUs, 2)
	assert.Equal(t, []string{"", ""}, []string{got.GPUs[0].Node, got.GPUs[1].Node})
}

// A cluster's GPUs are more than a chart's series, and its Nodes are read once
// for the polls that follow close together.
func TestGPUMetrics_ManyGPUs(t *testing.T) {
	var labels []map[string]string
	for i := range 80 {
		labels = append(labels, map[string]string{"gpu": fmt.Sprint(i), "UUID": fmt.Sprint(i), "Hostname": "node-a"})
	}
	f := gpus(t, labels...)
	var lists atomic.Int64
	f.clusters["dev"].kube.PrependReactor("list", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
		lists.Add(1)
		return false, nil, nil
	})
	for range 2 {
		got, err := f.core.GPUMetrics(context.Background(), "dev", "")
		require.NoError(t, err)
		assert.Len(t, got.GPUs, 80)
	}
	assert.EqualValues(t, 1, lists.Load())
}

func TestMetricsSource_DCGM(t *testing.T) {
	for _, tc := range []struct {
		name string
		gpus int
		want bool
	}{{"16 series", 16, true}, {"no series", 0, false}} {
		t.Run(tc.name, func(t *testing.T) {
			f, requests := rangeProm(t, func(w http.ResponseWriter, r *http.Request) {
				result := `{"metric":{},"value":[1,"1"]}`
				if strings.Contains(r.URL.Query().Get("query"), "DCGM") {
					result = ""
					if tc.gpus > 0 {
						result = fmt.Sprintf(`{"metric":{},"value":[1,"%d"]}`, tc.gpus)
					}
				}
				_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[`+result+`]}}`)
			})
			ctx := context.Background()
			detections := func() (n int) {
				for _, r := range requests() {
					if strings.HasPrefix(r.Get("query"), "count(DCGM_FI_DEV_GPU_UTIL ") {
						n++
					}
				}
				return n
			}
			for range 2 {
				st, err := f.core.MetricsSource(ctx, "dev")
				require.NoError(t, err)
				assert.Equal(t, tc.want, st.DCGM)
			}
			assert.Equal(t, 1, detections(), "kept for the connection")
			st, err := f.core.TestMetricsSource(ctx, "dev", f.core.tags("dev").MetricsSource(), "")
			require.NoError(t, err)
			assert.Equal(t, tc.want, st.DCGM)
			assert.Equal(t, 2, detections(), "Test asks again")
		})
	}
}

// A node whose exporter has stopped still charts what it reported in range.
func TestQueryMetrics_NodeGPUChartsOfStoppedExporter(t *testing.T) {
	f, requests := rangeProm(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		switch {
		case r.URL.Path != "/api/v1/query":
			matrix(w)
		case strings.HasPrefix(q, "count("):
			_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"1"]}]}}`)
		case strings.Contains(q, "[604800s]"):
			_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"Hostname":"node-a"},"value":[1,"1"]}]}}`)
		default:
			_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
		}
	})
	seedKube(t, f, node("node-a"))
	q := nodeQuery("gpu-util")
	q.Name, q.Range = "node-a", "7d"
	_, err := f.core.QueryMetrics(context.Background(), q)
	require.NoError(t, err)
	_, ranges := probesAndRanges(requests())
	require.Len(t, ranges, 1)
	assert.Contains(t, ranges[0], `{Hostname="node-a"}`)
}

// A node's four GPU charts read which labels name its GPUs once.
func TestQueryMetrics_NodeGPUChartsShareTheLabels(t *testing.T) {
	var reads atomic.Int64
	release := make(chan struct{})
	f, _ := rangeProm(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		result := ""
		switch {
		case r.URL.Path != "/api/v1/query":
			matrix(w)
			return
		case strings.HasPrefix(q, "count("):
			result = `{"metric":{},"value":[1,"1"]}`
		case strings.Contains(q, "last_over_time"):
			reads.Add(1)
			<-release
			result = `{"metric":{"Hostname":"node-a"},"value":[1,"1"]}`
		}
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[`+result+`]}}`)
	})
	seedKube(t, f, node("node-a"))
	var wg sync.WaitGroup
	for _, panel := range []string{"gpu-util", "gpu-fb", "gpu-temp", "gpu-power"} {
		wg.Go(func() {
			q := nodeQuery(panel)
			q.Name = "node-a"
			_, err := f.core.QueryMetrics(context.Background(), q)
			assert.NoError(t, err)
		})
	}
	require.Eventually(t, func() bool { return reads.Load() > 0 }, 5*time.Second, time.Millisecond)
	// Time for the other panels to ask, were they to.
	time.Sleep(200 * time.Millisecond)
	close(release)
	wg.Wait()
	assert.EqualValues(t, 1, reads.Load())
}

// A node's GPU charts select the series by the label that put them on it.
func TestQueryMetrics_NodeGPUCharts(t *testing.T) {
	f, requests := labelled(t, "dcgm_instance_address.json")
	got, err := f.core.QueryMetrics(context.Background(), nodeQuery("gpu-util"))
	require.NoError(t, err)
	assert.Equal(t, "percent", got.Unit)
	_, ranges := probesAndRanges(requests())
	require.Len(t, ranges, 0, "node n1 has no GPUs, so nothing is charted")
	assert.Empty(t, got.Series)

	q := nodeQuery("gpu-temp")
	q.Name = "node-a"
	got, err = f.core.QueryMetrics(context.Background(), q)
	require.NoError(t, err)
	assert.Equal(t, "celsius", got.Unit)
	_, ranges = probesAndRanges(requests())
	require.Len(t, ranges, 1)
	assert.Contains(t, ranges[0], `DCGM_FI_DEV_GPU_TEMP{instance="10.0.0.7:9400"}`)
}

func TestQueryMetrics_PodGPUUnits(t *testing.T) {
	f, requests := dcgmProm(t, func(string) dcgmVector { return nil })
	for panel, unit := range map[string]string{"gpu-util": "percent", "gpu-fb": "bytes", "gpu-temp": "celsius", "gpu-power": "watts"} {
		q := podQuery("1h")
		q.Panel = panel
		got, err := f.core.QueryMetrics(context.Background(), q)
		require.NoError(t, err)
		assert.Equal(t, unit, got.Unit, panel)
	}
	_, ranges := probesAndRanges(requests())
	require.Len(t, ranges, 4)
}

// Through the service proxy the GPU reads carry the user's credential, and a
// refusal from behind the proxy still leaves the cluster as it is.
func TestGPUMetrics_ThroughTheServiceProxy(t *testing.T) {
	p := newProm(t)
	f, _ := metricsFixture(t, p)
	setSource(t, f, "dev", config.MetricsSource{Mode: "service", Namespace: "m", Service: "p", Port: "web"})
	got, err := f.core.GPUMetrics(context.Background(), "dev", "")
	require.NoError(t, err)
	assert.True(t, got.DCGM)
	require.Len(t, got.GPUs, 1)

	p.setStatus(http.StatusForbidden)
	_, err = f.core.GPUMetrics(context.Background(), "dev", "")
	assert.Equal(t, apierr.Forbidden, apierr.As(err).Code)
	assert.NotEqual(t, cluster.AuthExpired, stateOf(f, "dev"))
}
