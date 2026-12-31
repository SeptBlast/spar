package core

import (
	"context"
	"strings"
	"time"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/metrics"
)

// MetricsQuery asks for one chart. Target is pod, container or node, Panel
// cpu, memory, network or filesystem (a container has only cpu and memory) or,
// for a pod or a node, gpu-util, gpu-fb, gpu-temp or gpu-power, and Range 1h, 6h, 24h or 7d. Name is the pod's or the node's.
type MetricsQuery struct {
	Cluster   string `json:"cluster"`
	Target    string `json:"target"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Container string `json:"container,omitempty"`
	Panel     string `json:"panel"`
	Range     string `json:"range"`
}

// MetricsSeries is one chart's data: every series has a point at every step of
// the range, with a nil value where Prometheus has none. Unit is cores, bytes,
// bytes/s, percent, celsius or watts. Truncated says some series were dropped. Basis, on a node chart
// with data, says what was measured: "node", the node's own cgroup, or
// "containers", the sum of the containers on it. Note says why a chart is left
// out, and takes its place.
type MetricsSeries struct {
	Unit      string           `json:"unit"`
	Series    []metrics.Series `json:"series"`
	Truncated bool             `json:"truncated"`
	Basis     string           `json:"basis,omitempty"`
	Note      string           `json:"note,omitempty"`
}

// The bases of a node chart.
const (
	basisNode       = "node"
	basisContainers = "containers"

	nodeNetworkNote = "Node network needs the node's own cgroup series, which this Prometheus does not collect."
)

// metricsRanges are the ranges a chart can cover and the step each is drawn
// at, about 240 points.
var metricsRanges = map[string]struct{ span, step time.Duration }{
	"1h":  {time.Hour, 15 * time.Second},
	"6h":  {6 * time.Hour, 90 * time.Second},
	"24h": {24 * time.Hour, 6 * time.Minute},
	"7d":  {7 * 24 * time.Hour, 42 * time.Minute},
}

var metricsUnits = map[string]string{
	"cpu": "cores", "memory": "bytes", "network": "bytes/s", "filesystem": "bytes",
	"gpu-util": "percent", "gpu-fb": "bytes", "gpu-temp": "celsius", "gpu-power": "watts",
}

// QueryMetrics reads one chart from the cluster's metrics source, up to now. It
// is a read, allowed on read-only clusters, and never dials. Without a source
// it is not_found with the source's Problem.
func (c *Core) QueryMetrics(ctx context.Context, q MetricsQuery) (MetricsSeries, error) {
	r, ok := metricsRanges[q.Range]
	if !ok {
		return MetricsSeries{}, apierr.New(apierr.Invalid, "the range must be 1h, 6h, 24h or 7d")
	}
	sel := metrics.Selector{Node: q.Name}
	if q.Target != "node" {
		sel = metrics.Selector{Namespace: q.Namespace, Pod: q.Name, Container: q.Container}
		if q.Namespace == "" || q.Target == "container" && q.Container == "" {
			return MetricsSeries{}, apierr.New(apierr.Invalid, "a namespace, a pod and, for a container chart, a container are required")
		}
	}
	if q.Name == "" {
		return MetricsSeries{}, apierr.New(apierr.Invalid, "a name is required")
	}
	// The window holds at least four steps, so no sample falls between points.
	window := max(4*r.step, 2*time.Minute)
	// An unknown pair is refused before anything is contacted.
	promql, err := metrics.PromQL(q.Target, q.Panel, sel, window)
	if err != nil {
		return MetricsSeries{}, err
	}
	client, st, source, err := c.resolvedMetrics(ctx, q.Cluster)
	if err != nil {
		return MetricsSeries{}, err
	}
	if client == nil {
		return MetricsSeries{}, apierr.New(apierr.NotFound, "%s", st.Problem)
	}
	// Both ends on the step, so that successive polls read the same instants.
	step := int64(r.step / time.Second)
	end := time.Unix(time.Now().Unix()/step*step, 0)
	start := end.Add(-r.span)
	read := func(promql string) (metrics.Result, error) {
		return client.QueryRange(ctx, promql, start, end, r.step)
	}
	var res metrics.Result
	basis, note := "", ""
	switch {
	case q.Target == "node" && strings.HasPrefix(q.Panel, "gpu-"):
		if sel.GPUMatchers, err = c.nodeGPUMatchers(ctx, q.Cluster, q.Name, r.span, client, source); err != nil {
			return MetricsSeries{}, err
		}
		if len(sel.GPUMatchers) == 0 {
			return MetricsSeries{Unit: metricsUnits[q.Panel], Series: []metrics.Series{}}, nil
		}
		if promql, err = metrics.PromQL(q.Target, q.Panel, sel, window); err == nil {
			res, err = read(promql)
		}
	case q.Target == "node":
		node := source.node(q.Name)
		if sel, err = c.nodeSelector(ctx, q.Cluster, q.Name, client, node); err != nil {
			return MetricsSeries{}, err
		}
		res, basis, note, err = readNode(q.Panel, sel, window, source, node, read)
	default:
		res, err = read(promql)
	}
	if err != nil {
		return MetricsSeries{}, err
	}
	for i := range res.Series {
		res.Series[i].Points = onGrid(res.Series[i].Points, start.UnixMilli(), r.step.Milliseconds(), int(r.span/r.step)+1)
	}
	return MetricsSeries{Unit: metricsUnits[q.Panel], Series: res.Series, Truncated: res.Truncated, Basis: basis, Note: note}, nil
}

// readNode reads a node panel from the node's root cgroup and, where that has
// nothing, from the sum of its containers. note says why there is no chart.
func readNode(panel string, sel metrics.Selector, window time.Duration, source *metricsSource, node *nodeSeries,
	read func(string) (metrics.Result, error),
) (res metrics.Result, basis, note string, err error) {
	// The network cannot be summed: it would be several times too high.
	summable := panel != "network"
	// The network has no containers' sum of its own to remember: it follows the
	// CPU panel's finding.
	basisOf := panel
	if !summable {
		basisOf = "cpu"
	}
	if !source.fromContainers(node, basisOf) {
		promql, err := metrics.PromQL("node", panel, sel, window)
		if err != nil {
			return res, "", "", err
		}
		if res, err = read(promql); err != nil || len(res.Series) > 0 {
			return res, basisNode, "", err
		}
	}
	if !summable {
		return metrics.Result{Series: []metrics.Series{}}, basisContainers, nodeNetworkNote, nil
	}
	promql, err := metrics.NodeContainersPromQL(panel, sel, window)
	if err != nil {
		return res, "", "", err
	}
	if res, err = read(promql); err != nil {
		return res, "", "", err
	}
	source.setFromContainers(node, panel, len(res.Series) > 0)
	if len(res.Series) == 0 {
		return res, "", "", nil
	}
	return res, basisContainers, "", nil
}

// onGrid puts points on the n steps from start (unix milliseconds). Prometheus
// leaves out the steps without a sample; a chart must show them as gaps.
func onGrid(points []metrics.Point, start, step int64, n int) []metrics.Point {
	out := make([]metrics.Point, n)
	for i := range out {
		out[i].T = start + int64(i)*step
	}
	for _, p := range points {
		if i := (p.T - start + step/2) / step; p.T >= start-step/2 && i < int64(n) {
			out[i].V = p.V
		}
	}
	return out
}
