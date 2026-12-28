package core

import (
	"context"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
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

// metricsServed reports whether conn serves metrics.k8s.io/v1beta1 pods,
// asking discovery at most once per connection (absent results expire after
// metricsAbsentTTL). A 503 (the aggregated API is down) is
// "unavailable" and is not cached.
func (c *Core) metricsServed(id string, conn *cluster.Conn) (bool, error) {
	c.metricsMu.Lock()
	p, ok := c.metricsAPI[id]
	c.metricsMu.Unlock()
	if ok && p.conn == conn && (p.served || time.Since(p.at) < metricsAbsentTTL) {
		return p.served, nil
	}
	served, err := servesPodMetrics(conn.Kube.Discovery(), conn.ExecAuth)
	if err != nil {
		return false, err
	}
	c.metricsMu.Lock()
	if c.metricsAPI == nil {
		c.metricsAPI = map[string]metricsProbe{}
	}
	c.metricsAPI[id] = metricsProbe{conn: conn, served: served, at: time.Now()}
	c.metricsMu.Unlock()
	return served, nil
}

// forgetMetrics drops a cluster's cached discovery result.
func (c *Core) forgetMetrics(id string) {
	c.metricsMu.Lock()
	delete(c.metricsAPI, id)
	c.metricsMu.Unlock()
}

// podMetricsGVR is metrics-server's PodMetrics resource.
var podMetricsGVR = schema.GroupVersionResource{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "pods"}

// Usage is a pod's current CPU (millicores, "250m") and memory (Mi or Gi,
// "128Mi", "2Gi") from metrics-server.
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
	conn, err := c.conn(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	served, err := c.metricsServed(clusterID, conn)
	if err != nil {
		return nil, c.apiError(clusterID, conn, err)
	}
	if !served {
		return nil, errMetricsMissing()
	}
	if len(namespaces) == 0 {
		namespaces = []string{metav1.NamespaceAll}
	}
	out := map[string]Usage{}
	for _, ns := range namespaces {
		list, err := conn.Dynamic.Resource(podMetricsGVR).Namespace(ns).List(ctx, metav1.ListOptions{})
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
		for i := range list.Items {
			pm := &list.Items[i]
			out[pm.GetNamespace()+"/"+pm.GetName()] = sumUsage(pm)
		}
	}
	return out, nil
}

// groupVersionLister is the discovery call PodMetrics needs.
type groupVersionLister interface {
	ServerResourcesForGroupVersion(groupVersion string) (*metav1.APIResourceList, error)
}

// servesPodMetrics reports whether discovery lists metrics.k8s.io/v1beta1
// pods. A 503 (APIService registered but its backend down) is the
// "unavailable" error and a rejected credential is returned as it is; any
// other discovery failure counts as not served.
func servesPodMetrics(d groupVersionLister, execAuth bool) (bool, error) {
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
		if r.Name == podMetricsGVR.Resource {
			return true, nil
		}
	}
	return false, nil
}

func sumUsage(pm *unstructured.Unstructured) Usage {
	cs, _, _ := unstructured.NestedSlice(pm.Object, "containers")
	var cpu, mem resource.Quantity
	for _, raw := range cs {
		c, _ := raw.(map[string]any)
		u, _ := c["usage"].(map[string]any)
		if q, err := resource.ParseQuantity(fmt.Sprint(u["cpu"])); err == nil {
			cpu.Add(q)
		}
		if q, err := resource.ParseQuantity(fmt.Sprint(u["memory"])); err == nil {
			mem.Add(q)
		}
	}
	return Usage{CPU: fmt.Sprintf("%dm", cpu.MilliValue()), Memory: formatMemory(mem)}
}

// formatMemory rounds to the nearest MiB and lets resource.Quantity pick
// the unit: whole GiB print as Gi, anything else as Mi.
func formatMemory(q resource.Quantity) string {
	const mi = 1 << 20
	n := (q.Value() + mi/2) / mi
	return resource.NewQuantity(n*mi, resource.BinarySI).String()
}
