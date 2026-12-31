package core

import (
	"context"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/pager"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cache"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

// ResourceLine is one resource row. RequestedFraction is Requested over
// Allocatable, clamped to 0..1 (0 when Allocatable is 0). Unit is "slices"
// for MIG profiles, else empty. LimitUnbounded (pod lines) means some
// container sets no limit for the resource, so Limits is empty.
type ResourceLine struct {
	Name              string  `json:"name"`
	Capacity          string  `json:"capacity"`
	Allocatable       string  `json:"allocatable"`
	Requested         string  `json:"requested"`
	Limits            string  `json:"limits"`
	RequestedFraction float64 `json:"requestedFraction"`
	Unit              string  `json:"unit,omitempty"`
	LimitUnbounded    bool    `json:"limitUnbounded,omitempty"`
	// Usage is the current use as a canonical quantity. The UI fills it from
	// NodeMetrics or PodMetrics; the backend summaries leave it empty.
	Usage string `json:"usage,omitempty"`
}

// unitOf is the display unit of a resource line: "slices" for MIG profiles.
func unitOf(name corev1.ResourceName) string {
	if strings.HasPrefix(string(name), "nvidia.com/mig-") && resources.IsAccelerator(string(name)) {
		return "slices"
	}
	return ""
}

// ResourceSummary is the resource view of one node: cpu, memory,
// ephemeral-storage, pods, then accelerator resources sorted by name.
type ResourceSummary struct {
	Lines       []ResourceLine         `json:"lines"`
	Accelerator *resources.Accelerator `json:"accelerator,omitempty"`
}

// GPUInventoryRow groups accelerator nodes by vendor, family and product.
// MIG nodes form their own rows: GPUs counts physical GPUs while Allocatable,
// Requested and Free are in Unit ("gpu" or "mig-slice"). Free ignores NotReady and cordoned nodes.
type GPUInventoryRow struct {
	Vendor      string `json:"vendor"`
	Family      string `json:"family"`
	Product     string `json:"product"`
	MIG         bool   `json:"mig"`
	Unit        string `json:"unit"`
	Nodes       int64  `json:"nodes"`
	GPUs        int64  `json:"gpus"`
	Allocatable int64  `json:"allocatable"`
	Requested   int64  `json:"requested"`
	Free        int64  `json:"free"`
	NotReady    int64  `json:"notReady"`
	Cordoned    int64  `json:"cordoned"`
}

// ClusterSummary is the cluster-wide resource totals plus the GPU inventory.
type ClusterSummary struct {
	Totals []ResourceLine    `json:"totals"`
	GPUs   []GPUInventoryRow `json:"gpus"`
}

// podPageSize is the page size for the cluster-wide pod list.
const podPageSize = 500

var baseResources = []corev1.ResourceName{
	corev1.ResourceCPU, corev1.ResourceMemory, corev1.ResourceEphemeralStorage, corev1.ResourcePods,
}

// usage holds summed pod requests and limits.
type usage struct{ req, lim corev1.ResourceList }

func newUsage() *usage { return &usage{req: corev1.ResourceList{}, lim: corev1.ResourceList{}} }

func addList(dst, src corev1.ResourceList) {
	for k, v := range src {
		cur := dst[k]
		cur.Add(v)
		dst[k] = cur
	}
}

// effective is the scheduler's rule: per resource, the larger of the sum over
// containers and the largest single init container.
func effective(p *corev1.Pod, pick func(corev1.ResourceRequirements) corev1.ResourceList) corev1.ResourceList {
	out := corev1.ResourceList{}
	for _, c := range p.Spec.Containers {
		addList(out, pick(c.Resources))
	}
	raise := func(cand corev1.ResourceList) {
		for k, v := range cand {
			if cur, ok := out[k]; !ok || v.Cmp(cur) > 0 {
				out[k] = v.DeepCopy()
			}
		}
	}
	// Walk init containers in order: a regular one runs alongside the
	// sidecars declared before it; all sidecars run with the main containers.
	sidecars := corev1.ResourceList{}
	for _, c := range p.Spec.InitContainers {
		if c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			addList(sidecars, pick(c.Resources))
			continue
		}
		cand := corev1.ResourceList{}
		addList(cand, pick(c.Resources))
		addList(cand, sidecars)
		raise(cand)
	}
	// Containers plus every sidecar.
	total := corev1.ResourceList{}
	for _, c := range p.Spec.Containers {
		addList(total, pick(c.Resources))
	}
	addList(total, sidecars)
	raise(total)
	return out
}

// podRequests and podLimits are a pod's effective requests and limits plus
// spec.overhead: the one source of truth for node, cluster and pod totals.
func podRequests(p *corev1.Pod) corev1.ResourceList {
	out := effective(p, func(r corev1.ResourceRequirements) corev1.ResourceList { return r.Requests })
	addList(out, p.Spec.Overhead)
	return out
}

func podLimits(p *corev1.Pod) corev1.ResourceList {
	out := effective(p, func(r corev1.ResourceRequirements) corev1.ResourceList { return r.Limits })
	addList(out, p.Spec.Overhead)
	return out
}

func (u *usage) addPod(p *corev1.Pod) {
	addList(u.req, podRequests(p))
	addList(u.lim, podLimits(p))
	pods := u.req[corev1.ResourcePods]
	pods.Add(*resource.NewQuantity(1, resource.DecimalSI))
	u.req[corev1.ResourcePods] = pods
}

func terminal(p *corev1.Pod) bool {
	return p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed
}

// fraction is requested/allocatable clamped to 0..1; 0 when allocatable is 0.
func fraction(requested, allocatable resource.Quantity) float64 {
	a := allocatable.AsApproximateFloat64()
	if a <= 0 {
		return 0
	}
	f := requested.AsApproximateFloat64() / a
	switch {
	case f < 0:
		return 0
	case f > 1:
		return 1
	}
	return f
}

func line(name corev1.ResourceName, capacity, alloc corev1.ResourceList, u *usage) ResourceLine {
	req, lim, cp, al := u.req[name], u.lim[name], capacity[name], alloc[name]
	l := ResourceLine{
		Name:              string(name),
		Capacity:          cp.String(),
		Allocatable:       al.String(),
		Requested:         req.String(),
		RequestedFraction: fraction(req, al),
		Unit:              unitOf(name),
	}
	if name != corev1.ResourcePods {
		l.Limits = lim.String()
	}
	return l
}

// lineNames returns the base resources then every accelerator resource found
// in the given lists, sorted by name.
func lineNames(lists ...corev1.ResourceList) []corev1.ResourceName {
	set := map[corev1.ResourceName]bool{}
	for _, l := range lists {
		for k := range l {
			if resources.IsAccelerator(string(k)) {
				set[k] = true
			}
		}
	}
	acc := make([]corev1.ResourceName, 0, len(set))
	for k := range set {
		acc = append(acc, k)
	}
	sort.Slice(acc, func(i, j int) bool { return acc[i] < acc[j] })
	return append(append([]corev1.ResourceName{}, baseResources...), acc...)
}

func nodeUnstructured(n *corev1.Node) (*unstructured.Unstructured, error) {
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(n)
	if err != nil {
		return nil, apierr.New(apierr.Internal, "convert node: %v", err)
	}
	return &unstructured.Unstructured{Object: m}, nil
}

// NodeResources reports capacity, allocatable, requested and limits for one
// node. Requested and limits sum the non-terminal pods scheduled on it.
func (c *Core) NodeResources(ctx context.Context, ref stream.ObjectRef) (ResourceSummary, error) {
	conn, err := c.conn(ctx, ref.Cluster)
	if err != nil {
		return ResourceSummary{}, err
	}
	node, err := conn.Kube.CoreV1().Nodes().Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		return ResourceSummary{}, c.apiError(ref.Cluster, conn, err)
	}
	sel := fields.OneTermEqualSelector("spec.nodeName", ref.Name).String()
	pods, err := conn.Kube.CoreV1().Pods("").List(ctx, metav1.ListOptions{FieldSelector: sel})
	if err != nil {
		return ResourceSummary{}, c.apiError(ref.Cluster, conn, err)
	}
	u := newUsage()
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.Spec.NodeName == ref.Name && !terminal(p) {
			u.addPod(p)
		}
	}
	sum := ResourceSummary{Lines: []ResourceLine{}}
	for _, n := range lineNames(node.Status.Capacity, node.Status.Allocatable) {
		sum.Lines = append(sum.Lines, line(n, node.Status.Capacity, node.Status.Allocatable, u))
	}
	nu, err := nodeUnstructured(node)
	if err != nil {
		return ResourceSummary{}, err
	}
	sum.Accelerator = resources.NodeAccelerator(nu)
	return sum, nil
}

func nodeReady(n *corev1.Node) bool {
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// ClusterSummary reports cluster-wide totals and the GPU inventory grouped by
// vendor, family and product. Pods come from a running cluster-wide pod
// informer when there is one, else they are listed once across all nodes.
func (c *Core) ClusterSummary(ctx context.Context, clusterID string) (ClusterSummary, error) {
	conn, err := c.conn(ctx, clusterID)
	if err != nil {
		return ClusterSummary{}, err
	}
	nodes, err := conn.Kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return ClusterSummary{}, c.apiError(clusterID, conn, err)
	}
	perNode := map[string]*usage{}
	for i := range nodes.Items {
		perNode[nodes.Items[i].Name] = newUsage()
	}
	if err := c.eachPod(ctx, clusterID, conn, "", func(p *corev1.Pod) {
		if u, ok := perNode[p.Spec.NodeName]; ok && !terminal(p) {
			u.addPod(p)
		}
	}); err != nil {
		return ClusterSummary{}, c.apiError(clusterID, conn, err)
	}

	capTotal, allocTotal, all := corev1.ResourceList{}, corev1.ResourceList{}, newUsage()
	type key struct {
		vendor, family, product string
		mig                     bool
	}
	inv := map[key]*GPUInventoryRow{}
	for i := range nodes.Items {
		n := &nodes.Items[i]
		u := perNode[n.Name]
		addList(capTotal, n.Status.Capacity)
		addList(allocTotal, n.Status.Allocatable)
		addList(all.req, u.req)
		addList(all.lim, u.lim)

		nu, err := nodeUnstructured(n)
		if err != nil {
			return ClusterSummary{}, err
		}
		a := resources.NodeAccelerator(nu)
		if a == nil {
			continue
		}
		k := key{a.Vendor, a.Family, a.Product, a.MIG}
		row := inv[k]
		if row == nil {
			row = &GPUInventoryRow{Vendor: a.Vendor, Family: a.Family, Product: a.Product, MIG: a.MIG, Unit: "gpu"}
			if a.MIG {
				row.Unit = "mig-slice"
			}
			inv[k] = row
		}
		requested := acceleratorRequested(a, u)
		ready, cordoned := nodeReady(n), n.Spec.Unschedulable
		row.Nodes++
		row.GPUs += a.Count
		row.Allocatable += a.Allocatable
		row.Requested += requested
		if !ready {
			row.NotReady++
		}
		if cordoned {
			row.Cordoned++
		}
		if ready && !cordoned {
			if free := a.Allocatable - requested; free > 0 {
				row.Free += free
			}
		}
	}

	sum := ClusterSummary{Totals: []ResourceLine{}, GPUs: []GPUInventoryRow{}}
	for _, n := range lineNames(capTotal, allocTotal) {
		sum.Totals = append(sum.Totals, line(n, capTotal, allocTotal, all))
	}
	for _, r := range inv {
		sum.GPUs = append(sum.GPUs, *r)
	}
	sort.Slice(sum.GPUs, func(i, j int) bool {
		a, b := sum.GPUs[i], sum.GPUs[j]
		if a.Vendor != b.Vendor {
			return a.Vendor < b.Vendor
		}
		if a.Family != b.Family {
			return a.Family < b.Family
		}
		return a.Product < b.Product
	})
	return sum, nil
}

// eachPod calls fn with every pod of namespace ("": the cluster); see
// eachListed.
func (c *Core) eachPod(ctx context.Context, clusterID string, conn *cluster.Conn, namespace string, fn func(*corev1.Pod)) error {
	return eachListed(ctx, c, clusterID, podsGVR, namespace,
		func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
			return conn.Kube.CoreV1().Pods(namespace).List(ctx, opts)
		}, fn)
}

// eachListed calls fn with every object of gvr in namespace ("": the
// cluster): from a synced informer that holds them if one is running (it is
// never started here), else from a paged list. A list error is returned as it
// is.
func eachListed[T any, P interface {
	*T
	runtime.Object
}](ctx context.Context, c *Core, clusterID string, gvr resources.GVR, namespace string, list pager.ListPageFunc, fn func(P)) error {
	items, cached := c.cache.PeekList(cache.Key{Cluster: clusterID, GVR: gvr, Namespace: namespace})
	only := ""
	if !cached && namespace != "" {
		items, cached = c.cache.PeekList(cache.Key{Cluster: clusterID, GVR: gvr})
		only = namespace
	}
	if cached {
		for _, o := range items {
			u, ok := o.(*unstructured.Unstructured)
			if !ok || only != "" && u.GetNamespace() != only {
				continue
			}
			v := P(new(T))
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, v); err != nil {
				return apierr.New(apierr.Internal, "convert %s: %v", gvr.Resource, err)
			}
			fn(v)
		}
		return nil
	}
	pg := pager.New(list)
	pg.PageSize = podPageSize
	return pg.EachListItem(ctx, metav1.ListOptions{}, func(o runtime.Object) error {
		if v, ok := o.(P); ok {
			fn(v)
		}
		return nil
	})
}

// acceleratorRequested sums pod requests for the node's accelerator resource
// (every MIG profile for MIG nodes).
func acceleratorRequested(a *resources.Accelerator, u *usage) int64 {
	var total int64
	for name, q := range u.req {
		n := string(name)
		if n == a.Resource || (a.MIG && strings.HasPrefix(n, "nvidia.com/mig-")) {
			total += q.Value()
		}
	}
	return total
}
