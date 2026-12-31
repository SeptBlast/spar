package core

import (
	"cmp"
	"context"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/metrics"
)

// GPUStat is one GPU, or MIG instance, as the DCGM exporter reports it now. A
// field it does not report is nil. Node is empty when the series do not say
// which node they are from.
type GPUStat struct {
	Node  string `json:"node"`
	Index string `json:"index"` // DCGM "gpu" label
	// Instance is the MIG GPU instance, when the GPU is split.
	Instance  string   `json:"instance,omitempty"`
	UUID      string   `json:"uuid"`
	Model     string   `json:"model"`
	Util      *float64 `json:"util"` // percent
	FBUsedMiB *float64 `json:"fbUsedMiB"`
	FBFreeMiB *float64 `json:"fbFreeMiB"`
	TempC     *float64 `json:"tempC"`
	PowerW    *float64 `json:"powerW"`
	LastXID   *float64 `json:"lastXid"`
	XIDs24h   *float64 `json:"xids24h"`
	Namespace string   `json:"namespace,omitempty"`
	Pod       string   `json:"pod,omitempty"`
}

// GPUMetricsResult is the GPUs of a node or a cluster. PodMapping says some
// series of the cluster name the pod using the GPU; DCGM that the source holds
// the exporter's series at all.
type GPUMetricsResult struct {
	GPUs       []GPUStat `json:"gpus"`
	PodMapping bool      `json:"podMapping"`
	DCGM       bool      `json:"dcgm"`
}

// gpuFields are the instant reads of GPUMetrics and where each value goes.
var gpuFields = []struct {
	name string
	of   func(*GPUStat) **float64
}{
	{"util", func(g *GPUStat) **float64 { return &g.Util }},
	{"fbUsed", func(g *GPUStat) **float64 { return &g.FBUsedMiB }},
	{"fbFree", func(g *GPUStat) **float64 { return &g.FBFreeMiB }},
	{"temp", func(g *GPUStat) **float64 { return &g.TempC }},
	{"power", func(g *GPUStat) **float64 { return &g.PowerW }},
	{"xid", func(g *GPUStat) **float64 { return &g.LastXID }},
}

// detectDCGM says whether the source holds DCGM series, asking once: a yes is
// kept with the source, a no for metricsAbsentTTL.
func detectDCGM(ctx context.Context, client metrics.Client, kept *flight[bool]) (bool, error) {
	return kept.get(ctx, func() (bool, time.Duration, error) {
		res, err := client.Query(ctx, metrics.GPUDetectPromQL, time.Time{})
		if err != nil {
			return false, 0, err
		}
		if len(res.Series) == 0 {
			return false, metricsAbsentTTL, nil
		}
		return true, keptForSource, nil
	})
}

// GPUMetrics reads the DCGM exporter's GPUs of one node, or of the cluster when
// node is empty, from the cluster's metrics source. XIDs24h is read for one node
// only, and left nil when that query alone fails. It is a read, allowed on
// read-only clusters, and never dials. Without a source it is not_found with
// the source's Problem; without DCGM series it is empty.
func (c *Core) GPUMetrics(ctx context.Context, clusterID, node string) (GPUMetricsResult, error) {
	none := GPUMetricsResult{GPUs: []GPUStat{}}
	client, st, source, err := c.resolvedMetrics(ctx, clusterID)
	if err != nil {
		return none, err
	}
	if client == nil {
		return none, apierr.New(apierr.NotFound, "%s", st.Problem)
	}
	found, err := detectDCGM(ctx, client, &source.dcgm)
	if err != nil || !found {
		return none, err
	}
	nodes, err := c.gpuNodes(ctx, clusterID, source)
	if err != nil {
		return none, err
	}
	queries := make([]string, 0, len(gpuFields)+1)
	for _, f := range gpuFields {
		queries = append(queries, metrics.GPUInstantPromQL(f.name))
	}
	// A day of one-minute steps is costly: only a node's table shows the count.
	if node != "" {
		queries = append(queries, metrics.GPUXIDChangesPromQL)
	}
	replies := make([]metrics.Result, len(queries))
	errs := make([]error, len(queries))
	var wg sync.WaitGroup
	for i, q := range queries {
		wg.Go(func() { replies[i], errs[i] = client.Instant(ctx, q) })
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil && (i < len(gpuFields) || apierr.As(err).Code == apierr.AuthExpired) {
			return none, err
		}
	}
	var xids metrics.Result
	if node != "" {
		xids = replies[len(gpuFields)]
	}
	out := joinGPUs(replies[:len(gpuFields)], xids, nodes)
	out.DCGM = true
	if node != "" {
		out.GPUs = slices.DeleteFunc(out.GPUs, func(g GPUStat) bool { return g.Node != node })
	}
	return out, nil
}

// gpuKey is one GPU, or MIG instance, of one node or, where no node is known,
// of one exporter.
type gpuKey struct{ node, exporter, index, instance string }

// joinGPUs joins the gpuFields' replies, in their order, and the XID counts
// into one row per GPU and pod.
func joinGPUs(fields []metrics.Result, xids metrics.Result, nodes map[string]string) GPUMetricsResult {
	type rowKey struct {
		gpu            gpuKey
		namespace, pod string
	}
	keyOf := func(l map[string]string) gpuKey {
		k := gpuKey{index: l["gpu"], instance: l["GPU_I_ID"]}
		if k.node, _ = dcgmNode(l, nodes); k.node == "" {
			k.exporter = cmp.Or(uuid(l), l["Hostname"], l["hostname"], l["instance"])
		}
		return k
	}
	// Jobs where a scrape config renamed the exporter's pod labels: there a
	// plain pod label is the scrape target's.
	renamed := map[string]bool{}
	for _, reply := range fields {
		for _, s := range reply.Series {
			if s.Labels["exported_pod"] != "" {
				renamed[s.Labels["job"]] = true
			}
		}
	}
	out := GPUMetricsResult{GPUs: []GPUStat{}}
	rows := map[rowKey]*GPUStat{}
	for i, reply := range fields {
		for _, s := range reply.Series {
			v := value(s)
			if v == nil {
				continue
			}
			g := keyOf(s.Labels)
			ns, pod := gpuWorkload(s.Labels, renamed[s.Labels["job"]])
			k := rowKey{g, ns, pod}
			row := rows[k]
			if row == nil {
				row = &GPUStat{Node: g.node, Index: g.index, Instance: g.instance,
					UUID: uuid(s.Labels), Model: s.Labels["modelName"], Namespace: ns, Pod: pod}
				rows[k] = row
				out.PodMapping = out.PodMapping || pod != ""
			}
			*gpuFields[i].of(row) = v
		}
	}
	// The counts are by GPU alone, whatever node or exporter reported it.
	type device struct{ uuid, instance string }
	changes := map[device]*float64{}
	for _, s := range xids.Series {
		changes[device{uuid(s.Labels), s.Labels["GPU_I_ID"]}] = value(s)
	}
	shared := map[gpuKey]int{}
	for k := range rows {
		shared[k.gpu]++
	}
	for k, row := range rows {
		if row.UUID != "" {
			row.XIDs24h = changes[device{row.UUID, row.Instance}]
		}
		// Of a shared GPU, the free memory is the device's, not a pod's.
		if row.Pod != "" && shared[k.gpu] > 1 {
			row.FBFreeMiB = nil
		}
		out.GPUs = append(out.GPUs, *row)
	}
	slices.SortFunc(out.GPUs, func(a, b GPUStat) int {
		return cmp.Or(strings.Compare(a.Node, b.Node), number(a.Index)-number(b.Index),
			number(a.Instance)-number(b.Instance), strings.Compare(a.UUID, b.UUID),
			strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Pod, b.Pod))
	})
	return out
}

// uuid is a GPU's, under either of the exporter's label names.
func uuid(l map[string]string) string { return cmp.Or(l["UUID"], l["uuid"]) }

func number(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func value(s metrics.Series) *float64 {
	if len(s.Points) == 0 {
		return nil
	}
	return s.Points[0].V
}

// dcgmNode is the node a series is from and the label that says so: the labels a
// scrape config sets first, since the exporter's Hostname (hostname since 4.8.3)
// is its pod's name unless it is told the node's, and last the instance's host.
// nodes names the cluster's nodes by name and internal address, so that a
// value naming none of them is not taken for a node; it is nil when the Nodes
// may not be listed: the labels are then believed, but not an instance that is
// only an address.
func dcgmNode(l map[string]string, nodes map[string]string) (node string, by metrics.Matcher) {
	for _, label := range []string{"node", "kubernetes_node", "Hostname", "hostname", "instance"} {
		v := l[label]
		host := v
		if h, _, err := net.SplitHostPort(v); err == nil && label == "instance" {
			host = h
		}
		switch {
		case nodes != nil:
			host = nodes[host]
		case label == "instance" && net.ParseIP(host) != nil:
			host = ""
		}
		if host != "" {
			return host, metrics.Matcher{Name: label, Value: v}
		}
	}
	return "", metrics.Matcher{}
}

// exporterContainers are the exporter's container in its Helm chart and in the
// GPU Operator.
var exporterContainers = []string{"exporter", "nvidia-dcgm-exporter"}

// gpuWorkload is the pod using a series' GPU. A scrape config that does not
// honour the exporter's labels renames them exported_*, and then pod and
// namespace are the exporter's own, as they are on a GPU nothing uses. renamed
// says the series' job has renamed ones.
func gpuWorkload(l map[string]string, renamed bool) (namespace, pod string) {
	if p := l["exported_pod"]; p != "" {
		return l["exported_namespace"], p
	}
	p := l["pod"]
	if renamed || slices.Contains(exporterContainers, l["container"]) ||
		strings.Contains(p, "dcgm-exporter") || p == l["Hostname"] || p == l["hostname"] {
		return "", ""
	}
	return l["namespace"], p
}

// gpuNodes names the cluster's nodes by name and internal address, or is nil
// when the user may not list them.
func (c *Core) gpuNodes(ctx context.Context, clusterID string, source *metricsSource) (map[string]string, error) {
	return source.addresses.get(ctx, func() (map[string]string, time.Duration, error) {
		conn, err := c.conn(ctx, clusterID)
		if err != nil {
			return nil, 0, err
		}
		nodes := map[string]string{}
		err = eachListed(ctx, c, clusterID, nodesGVR, "",
			func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
				return conn.Kube.CoreV1().Nodes().List(ctx, opts)
			},
			func(n *corev1.Node) {
				nodes[n.Name] = n.Name
				for _, a := range n.Status.Addresses {
					if a.Type == corev1.NodeInternalIP {
						nodes[a.Address] = n.Name
					}
				}
			})
		switch {
		case apierrors.IsForbidden(err):
			return nil, nodeAddressTTL, nil
		case err != nil:
			return nil, 0, c.apiError(clusterID, conn, err)
		}
		return nodes, nodeAddressTTL, nil
	})
}

func (m *metricsSource) gpuRangeLabels(span time.Duration) *flight[[]metrics.Series] {
	m.nodesMu.Lock()
	defer m.nodesMu.Unlock()
	f := m.gpuLabels[span]
	if f == nil {
		f = &flight[[]metrics.Series]{}
		if m.gpuLabels == nil {
			m.gpuLabels = map[time.Duration]*flight[[]metrics.Series]{}
		}
		m.gpuLabels[span] = f
	}
	return f
}

// nodeGPUMatchers are the labels and values that put series on node during the
// last span; a GPU chart selects its range by them. There are none for a node
// without GPUs.
func (c *Core) nodeGPUMatchers(ctx context.Context, clusterID, node string, span time.Duration, client metrics.Client, source *metricsSource) ([]metrics.Matcher, error) {
	found, err := detectDCGM(ctx, client, &source.dcgm)
	if err != nil || !found {
		return nil, err
	}
	nodes, err := c.gpuNodes(ctx, clusterID, source)
	if err != nil {
		return nil, err
	}
	// The query names every node's GPUs, so it is shared by span alone.
	series, err := source.gpuRangeLabels(span).get(ctx, func() ([]metrics.Series, time.Duration, error) {
		res, err := client.Instant(ctx, metrics.GPURangeSeriesPromQL(span))
		return res.Series, nodeAddressTTL, err
	})
	if err != nil {
		return nil, err
	}
	var out []metrics.Matcher
	for _, s := range series {
		if on, by := dcgmNode(s.Labels, nodes); on == node && !slices.Contains(out, by) {
			out = append(out, by)
		}
	}
	return out, nil
}
