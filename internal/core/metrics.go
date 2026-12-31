package core

import (
	"context"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/stream"
)

// metricsAbsentTTL is how long "metrics.k8s.io is not served" is trusted
// before discovery is asked again (metrics-server may be installed later).
// A served result is kept for the life of the connection.
const metricsAbsentTTL = 5 * time.Minute

// metricsProbe is a cached metrics.k8s.io discovery result for one Conn.
type metricsProbe struct {
	conn   *cluster.Conn
	served bool
	at     time.Time
}

func errMetricsMissing() error {
	return apierr.New(apierr.NotFound, "metrics-server is not installed")
}

func errMetricsUnavailable() error {
	return apierr.New(apierr.Unreachable, "metrics-server is unavailable")
}

// metricsProbeKey identifies a cached discovery result: discovery is
// remembered per cluster and resource.
type metricsProbeKey struct{ cluster, resource string }

// metricsServed reports whether conn serves the metrics.k8s.io/v1beta1
// resource, asking discovery at most once per connection (absent results
// expire after metricsAbsentTTL). A 503 (the aggregated API is down) is
// "unavailable" and is not cached.
func (c *Core) metricsServed(id string, conn *cluster.Conn, resource string) (bool, error) {
	key := metricsProbeKey{id, resource}
	c.metricsMu.Lock()
	p, ok := c.metricsAPI[key]
	c.metricsMu.Unlock()
	if ok && p.conn == conn && (p.served || time.Since(p.at) < metricsAbsentTTL) {
		return p.served, nil
	}
	served, err := servesMetrics(conn.Kube.Discovery(), conn.ExecAuth, resource)
	if err != nil {
		return false, err
	}
	c.metricsMu.Lock()
	if c.metricsAPI == nil {
		c.metricsAPI = map[metricsProbeKey]metricsProbe{}
	}
	c.metricsAPI[key] = metricsProbe{conn: conn, served: served, at: time.Now()}
	c.metricsMu.Unlock()
	return served, nil
}

// forgetMetrics drops a cluster's cached discovery results and metrics source.
func (c *Core) forgetMetrics(id string) {
	c.metricsMu.Lock()
	delete(c.metricsAPI, metricsProbeKey{id, podMetricsGVR.Resource})
	delete(c.metricsAPI, metricsProbeKey{id, nodeMetricsGVR.Resource})
	delete(c.metricsSources, id)
	delete(c.metricsReviews, id)
	c.metricsMu.Unlock()
}

// metrics-server's PodMetrics and NodeMetrics resources.
var (
	podMetricsGVR  = schema.GroupVersionResource{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "pods"}
	nodeMetricsGVR = schema.GroupVersionResource{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "nodes"}
)

// Usage is the current CPU (millicores, "250m") and memory (Mi or Gi,
// "128Mi", "2Gi") of a pod, node or container from metrics-server.
type Usage struct {
	CPU    string `json:"cpu"`
	Memory string `json:"memory"`
}

// PodMetrics returns current usage per pod, keyed "namespace/name", summed
// over the pod's containers, for the given namespaces (empty: all). When
// metrics.k8s.io is not served it is NotFound "metrics-server is not
// installed"; a 503 from the aggregated API is Unreachable "metrics-server
// is unavailable". It never dials.
func (c *Core) PodMetrics(ctx context.Context, clusterID string, namespaces []string) (map[string]Usage, error) {
	if len(namespaces) == 0 {
		namespaces = []string{metav1.NamespaceAll}
	}
	items, err := c.listMetrics(ctx, clusterID, podMetricsGVR, namespaces, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make(map[string]Usage, len(items))
	for i := range items {
		pm := &items[i]
		out[pm.GetNamespace()+"/"+pm.GetName()] = sumUsage(pm)
	}
	return out, nil
}

// NodeMetrics returns current usage per node, keyed by node name. Errors are
// PodMetrics's. It never dials.
func (c *Core) NodeMetrics(ctx context.Context, clusterID string) (map[string]Usage, error) {
	// metav1.NamespaceAll: nodes are cluster-scoped.
	items, err := c.listMetrics(ctx, clusterID, nodeMetricsGVR, []string{metav1.NamespaceAll}, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make(map[string]Usage, len(items))
	for i := range items {
		u, _ := items[i].Object["usage"].(map[string]any)
		var t usageTotal
		t.add(u)
		out[items[i].GetName()] = t.usage()
	}
	return out, nil
}

// ContainerMetrics returns one pod's current usage per container, keyed by
// container name; empty while metrics-server has no sample for the pod.
// Errors are PodMetrics's. It never dials.
func (c *Core) ContainerMetrics(ctx context.Context, ref stream.ObjectRef) (map[string]Usage, error) {
	// A list by name, not a get: a get cannot tell a pod without a sample
	// from an API that is no longer served.
	opts := metav1.ListOptions{FieldSelector: fields.OneTermEqualSelector("metadata.name", ref.Name).String()}
	items, err := c.listMetrics(ctx, ref.Cluster, podMetricsGVR, []string{ref.Namespace}, opts)
	if err != nil {
		return nil, err
	}
	out := map[string]Usage{}
	for i := range items {
		if items[i].GetName() != ref.Name {
			continue
		}
		cs, _ := items[i].Object["containers"].([]any)
		for _, raw := range cs {
			cm, _ := raw.(map[string]any)
			name, _ := cm["name"].(string)
			u, _ := cm["usage"].(map[string]any)
			var t usageTotal
			t.add(u)
			out[name] = t.usage()
		}
	}
	return out, nil
}

// listMetrics lists a metrics.k8s.io resource in namespaces, mapping errors
// to the metrics-server contract.
func (c *Core) listMetrics(ctx context.Context, clusterID string, gvr schema.GroupVersionResource, namespaces []string, opts metav1.ListOptions) ([]unstructured.Unstructured, error) {
	conn, err := c.conn(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	served, err := c.metricsServed(clusterID, conn, gvr.Resource)
	if err != nil {
		return nil, c.apiError(clusterID, conn, err)
	}
	if !served {
		return nil, errMetricsMissing()
	}
	var items []unstructured.Unstructured
	for _, ns := range namespaces {
		list, err := conn.Dynamic.Resource(gvr).Namespace(ns).List(ctx, opts)
		if err != nil {
			switch {
			case apierrors.IsNotFound(err):
				c.forgetMetrics(clusterID)
				return nil, errMetricsMissing()
			case apierrors.IsServiceUnavailable(err):
				return nil, errMetricsUnavailable()
			}
			return nil, c.apiError(clusterID, conn, err)
		}
		items = append(items, list.Items...)
	}
	return items, nil
}

// groupVersionLister is the discovery call the metrics reads need.
type groupVersionLister interface {
	ServerResourcesForGroupVersion(groupVersion string) (*metav1.APIResourceList, error)
}

// servesMetrics reports whether discovery lists the metrics.k8s.io/v1beta1
// resource. A 503 (APIService registered but its backend down) is the
// "unavailable" error and a rejected credential is returned as it is; any
// other discovery failure counts as not served.
func servesMetrics(d groupVersionLister, execAuth bool, resource string) (bool, error) {
	l, err := d.ServerResourcesForGroupVersion(podMetricsGVR.GroupVersion().String())
	if apierrors.IsServiceUnavailable(err) {
		return false, errMetricsUnavailable()
	}
	if authFailure(err, execAuth) {
		return false, err
	}
	if err != nil || l == nil {
		return false, nil
	}
	for _, r := range l.APIResources {
		if r.Name == resource {
			return true, nil
		}
	}
	return false, nil
}

func sumUsage(pm *unstructured.Unstructured) Usage {
	cs, _ := pm.Object["containers"].([]any)
	var t usageTotal
	for _, raw := range cs {
		c, _ := raw.(map[string]any)
		u, _ := c["usage"].(map[string]any)
		t.add(u)
	}
	return t.usage()
}

// usageTotal adds up metrics.k8s.io "usage" maps.
type usageTotal struct{ cpu, mem resource.Quantity }

func (t *usageTotal) add(u map[string]any) {
	if q, err := resource.ParseQuantity(fmt.Sprint(u["cpu"])); err == nil {
		t.cpu.Add(q)
	}
	if q, err := resource.ParseQuantity(fmt.Sprint(u["memory"])); err == nil {
		t.mem.Add(q)
	}
}

func (t *usageTotal) usage() Usage {
	return Usage{CPU: fmt.Sprintf("%dm", t.cpu.MilliValue()), Memory: formatMemory(t.mem)}
}

// formatMemory rounds to the nearest MiB and lets resource.Quantity pick
// the unit: whole GiB print as Gi, anything else as Mi.
func formatMemory(q resource.Quantity) string {
	const mi = 1 << 20
	n := (q.Value() + mi/2) / mi
	return resource.NewQuantity(n*mi, resource.BinarySI).String()
}
