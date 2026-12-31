package core

import (
	"context"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/metrics"
)

const (
	// metricsBasisTTL is how long a node found without its root cgroup is
	// read from its containers before the cgroup is asked for again.
	metricsBasisTTL = 5 * time.Minute
	// nodeAddressTTL lets the panels of one poll share a read of the Node.
	nodeAddressTTL = 30 * time.Second
	// keptForSource outlasts any source, which is dropped with its connection.
	keptForSource = 100 * 365 * 24 * time.Hour
)

// nodeSeries is how one node's series are read through one source.
type nodeSeries struct {
	// labelled says they carry the node label.
	labelled flight[bool]
	// addresses are the node's internal ones.
	addresses flight[[]string]
	// containersAt is when the containers, not the root cgroup, last gave a
	// panel; guarded by metricsSource.nodesMu. It is per panel: the root
	// cgroup's series can be missing for one of them alone (a filesystem that
	// is no /dev/ device).
	containersAt map[string]time.Time
}

func (m *metricsSource) node(name string) *nodeSeries {
	m.nodesMu.Lock()
	defer m.nodesMu.Unlock()
	n := m.nodes[name]
	if n == nil {
		n = &nodeSeries{}
		if m.nodes == nil {
			m.nodes = map[string]*nodeSeries{}
		}
		m.nodes[name] = n
	}
	return n
}

func (m *metricsSource) fromContainers(n *nodeSeries, panel string) bool {
	m.nodesMu.Lock()
	defer m.nodesMu.Unlock()
	return time.Since(n.containersAt[panel]) < metricsBasisTTL
}

// setFromContainers records, or with false forgets, that n's panel is read from
// its containers.
func (m *metricsSource) setFromContainers(n *nodeSeries, panel string, yes bool) {
	m.nodesMu.Lock()
	defer m.nodesMu.Unlock()
	if !yes {
		delete(n.containersAt, panel)
		return
	}
	if n.containersAt == nil {
		n.containersAt = map[string]time.Time{}
	}
	n.containersAt[panel] = time.Now()
}

// nodeSelector finds name's series: by the node label where the source has it
// (a "no", which an empty Prometheus also gives, is trusted for
// metricsAbsentTTL), else by instance.
func (c *Core) nodeSelector(ctx context.Context, clusterID, name string, client metrics.Client, n *nodeSeries) (metrics.Selector, error) {
	sel := metrics.Selector{Node: name}
	labelled, err := n.labelled.get(ctx, func() (bool, time.Duration, error) {
		res, err := client.Query(ctx, metrics.NodeProbePromQL(name), time.Time{})
		if err != nil {
			return false, 0, err
		}
		if len(res.Series) == 0 {
			return false, metricsAbsentTTL, nil
		}
		return true, keptForSource, nil
	})
	if err != nil || labelled {
		return sel, err
	}
	sel.ByInstance = true
	sel.NodeIPs, err = n.addresses.get(ctx, func() ([]string, time.Duration, error) {
		ips, err := c.nodeIPs(ctx, clusterID, name)
		return ips, nodeAddressTTL, err
	})
	return sel, err
}

// nodeIPs are the node's internal addresses.
func (c *Core) nodeIPs(ctx context.Context, clusterID, name string) ([]string, error) {
	conn, err := c.conn(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	node, err := conn.Kube.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, c.apiError(clusterID, conn, err)
	}
	var ips []string
	for _, a := range node.Status.Addresses {
		if a.Type == corev1.NodeInternalIP {
			ips = append(ips, a.Address)
		}
	}
	return ips, nil
}

// flight is a value fetched once for the callers that want it at the same
// time, and kept for as long as the fetch says. A failure is shared by those
// waiting and then forgotten.
type flight[T any] struct {
	mu   sync.Mutex
	call *flightCall[T]
}

// flightCall's fields are set before done is closed. abandoned says the fetch
// failed after its own caller's context had ended.
type flightCall[T any] struct {
	done      chan struct{}
	val       T
	err       error
	abandoned bool
	until     time.Time
}

// get returns the value, fetched by fetch under ctx when none is fresh or on
// the way. A caller that waited for one abandoned by its first caller fetches
// once more.
func (f *flight[T]) get(ctx context.Context, fetch func() (T, time.Duration, error)) (T, error) {
	for retried := false; ; retried = true {
		f.mu.Lock()
		call := f.call
		if call != nil {
			select {
			case <-call.done:
				if !time.Now().Before(call.until) {
					call = nil
				}
			default:
			}
		}
		if call == nil {
			return f.lead(ctx, fetch)
		}
		f.mu.Unlock()
		select {
		case <-call.done:
			if !call.abandoned || retried || ctx.Err() != nil {
				return call.val, call.err
			}
		case <-ctx.Done():
			var zero T
			return zero, apierr.New(apierr.Unreachable, "%v", ctx.Err())
		}
	}
}

// lead runs fetch for the callers that come while it does. f.mu is held, and
// released.
func (f *flight[T]) lead(ctx context.Context, fetch func() (T, time.Duration, error)) (T, error) {
	call := &flightCall[T]{done: make(chan struct{})}
	f.call = call
	f.mu.Unlock()
	defer close(call.done)
	val, ttl, err := fetch()
	call.val, call.err = val, err
	if err == nil {
		call.until = time.Now().Add(ttl)
	} else {
		call.abandoned = ctx.Err() != nil
	}
	return val, err
}
