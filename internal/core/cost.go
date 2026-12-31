package core

import (
	"cmp"
	"context"
	"maps"
	"math"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cache"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/resources"
)

const (
	defaultCurrency = "USD"
	// The CostSummary sources: the cluster's own prices, or config's.
	sourceCluster = "cluster"
	sourceDefault = "default"
	// defaultGPUKey is the gpuHour entry for GPUs no other entry names.
	defaultGPUKey = "default"
	hoursPerMonth = 730
)

var (
	replicaSetsGVR = resources.GVR{Group: "apps", Version: "v1", Resource: "replicasets"}
	jobsGVR        = resources.GVR{Group: "batch", Version: "v1", Resource: "jobs"}
)

// CostLine is the request cost per hour of one namespace or workload. Month is
// Total over 730 hours. DefaultGPU says some GPU was priced by "default".
type CostLine struct {
	Namespace  string  `json:"namespace"`
	Owner      string  `json:"owner,omitempty"` // "Deployment/web"; empty on namespace rows
	Pods       int     `json:"pods"`
	CPUHour    float64 `json:"cpuHour"`
	MemoryHour float64 `json:"memoryHour"`
	GPUHour    float64 `json:"gpuHour"`
	Total      float64 `json:"total"`
	Month      float64 `json:"month"`
	DefaultGPU bool    `json:"defaultGpu"`
	MIG        bool    `json:"mig,omitempty"` // some MIG slice is priced as a whole GPU
}

// CostSummary is the request cost per namespace and per top-level owner, the
// most expensive first. Priced is false when no price is set. Unpriced names
// the GPU products that have neither a price nor a default. Notices say what is
// left out or could not be read. Source says which prices were used: the
// "cluster"'s own or the "default" ones.
type CostSummary struct {
	Source     string     `json:"source"`
	Currency   string     `json:"currency"`
	Priced     bool       `json:"priced"`
	Namespaces []CostLine `json:"namespaces"`
	Workloads  []CostLine `json:"workloads"`
	Unpriced   []string   `json:"unpriced"`
	Notices    []string   `json:"notices,omitempty"`
}

// costsOf is cfg's default prices with the currency filled in.
func costsOf(cfg *config.Config) config.Costs {
	var out config.Costs
	if cfg.Costs != nil {
		out = *cfg.Costs
	}
	out.Currency = cmp.Or(out.Currency, defaultCurrency)
	return out
}

// validClusterCosts is costs' validation error, naming the cluster.
func validClusterCosts(id string, costs *config.Costs) error {
	if costs == nil {
		return nil
	}
	if err := costs.Validate(); err != nil {
		return apierr.New(apierr.Invalid, "cluster %q: %s", id, apierr.As(err).Message)
	}
	return nil
}

// pricesFor is the prices of a cluster and where they come from: its own
// block, which replaces the default one entirely, else the default one.
// config.yaml may have been edited by hand, so they are checked here.
func (c *Core) pricesFor(id string) (config.Costs, string, error) {
	if own := c.tags(id).Costs; own != nil {
		prices := *own
		prices.Currency = cmp.Or(prices.Currency, defaultCurrency)
		return prices, sourceCluster, validClusterCosts(id, own)
	}
	prices := costsOf(c.clusters.Config())
	return prices, sourceDefault, prices.Validate()
}

// storedCosts is how config.yaml keeps s: nothing for the defaults.
func storedCosts(s config.Costs) *config.Costs {
	s.Currency = strings.TrimSpace(s.Currency)
	if s.Currency == defaultCurrency {
		s.Currency = ""
	}
	if s.Currency == "" && s.CPUCoreHour == 0 && s.MemoryGiBHour == 0 && len(s.GPUHour) == 0 {
		return nil
	}
	return &s
}

// gpuPrice looks a up by product (the most specific key that names it), then
// family, then "default". a is nil when the GPU's node is unknown. key is the
// entry that priced it.
func gpuPrice(prices map[string]float64, a *resources.Accelerator) (key string, price float64, ok bool) {
	if a != nil {
		// The most specific key that names the product: most tokens, then
		// longest.
		best, tokens := "", 0
		for key := range prices {
			if strings.EqualFold(key, defaultGPUKey) {
				continue
			}
			n := resources.ProductMatch(a.Product, key)
			if n > 0 && cmp.Or(cmp.Compare(n, tokens), cmp.Compare(len(key), len(best)), cmp.Compare(best, key)) > 0 {
				best, tokens = key, n
			}
		}
		if tokens > 0 {
			return best, prices[best], true
		}
		for key, v := range prices {
			if strings.EqualFold(key, a.Family) {
				return key, v, true
			}
		}
	}
	for key, v := range prices {
		if strings.EqualFold(key, defaultGPUKey) {
			return key, v, true
		}
	}
	return "", 0, false
}

// costOwner identifies a pod's owner within a namespace.
type costOwner struct{ namespace, kind, name string }

// gpuUse is the GPUs one owner requests on one node.
type gpuUse struct {
	owner          costOwner
	node, resource string
}

// costSum is the requests behind one row, in integers so that the order of
// adding cannot change a total; they are priced once, in line.
type costSum struct {
	pods             int
	milliCPU, memory int64
	gpus             map[float64]int64 // GPUs per price per hour
	defaultGPU, mig  bool
}

func (s *costSum) addGPUs(price float64, n int64) {
	if s.gpus == nil {
		s.gpus = map[float64]int64{}
	}
	total := s.gpus[price]
	addSaturating(&total, n)
	s.gpus[price] = total
}

func (s *costSum) merge(o *costSum) {
	s.pods += o.pods
	addSaturating(&s.milliCPU, o.milliCPU)
	addSaturating(&s.memory, o.memory)
	for price, n := range o.gpus {
		s.addGPUs(price, n)
	}
	s.defaultGPU = s.defaultGPU || o.defaultGPU
	s.mig = s.mig || o.mig
}

func (s *costSum) line(namespace, owner string, prices config.Costs) CostLine {
	l := CostLine{
		Namespace:  namespace,
		Owner:      owner,
		Pods:       s.pods,
		CPUHour:    float64(s.milliCPU) / 1000 * prices.CPUCoreHour,
		MemoryHour: float64(s.memory) / (1 << 30) * prices.MemoryGiBHour,
		DefaultGPU: s.defaultGPU,
		MIG:        s.mig,
	}
	for _, price := range slices.Sorted(maps.Keys(s.gpus)) {
		l.GPUHour += float64(s.gpus[price]) * price
	}
	l.Total = l.CPUHour + l.MemoryHour + l.GPUHour
	l.Month = l.Total * hoursPerMonth
	return l
}

// costTally collects pod requests by direct controller.
type costTally struct {
	sums map[costOwner]*costSum
	gpus map[gpuUse]int64
}

// saturated and saturatedMilli are q's value and millivalue, stopping at the
// largest int64.
func saturated(q resource.Quantity) int64 {
	if q.CmpInt64(math.MaxInt64) >= 0 {
		return math.MaxInt64
	}
	return q.Value()
}

func saturatedMilli(q resource.Quantity) int64 {
	if q.CmpInt64(math.MaxInt64/1000) >= 0 {
		return math.MaxInt64
	}
	return q.MilliValue()
}

func (t *costTally) add(p *corev1.Pod) {
	if terminal(p) {
		return
	}
	k := costOwner{p.Namespace, "Pod", p.Name}
	// A static pod's controller is its node: it is a bare pod.
	if o := metav1.GetControllerOfNoCopy(p); o != nil && o.Kind != "Node" {
		k.kind, k.name = o.Kind, o.Name
	}
	sum := t.sums[k]
	if sum == nil {
		sum = &costSum{}
		t.sums[k] = sum
	}
	sum.pods++
	for name, q := range podRequests(p) {
		switch {
		case name == corev1.ResourceCPU:
			addSaturating(&sum.milliCPU, saturatedMilli(q))
		case name == corev1.ResourceMemory:
			addSaturating(&sum.memory, saturated(q))
		case resources.IsAccelerator(string(name)) && q.Sign() > 0:
			use := gpuUse{k, p.Spec.NodeName, string(name)}
			n := t.gpus[use]
			addSaturating(&n, saturated(q))
			t.gpus[use] = n
		}
	}
}

// CostSummary prices the requests of the non-terminal pods of the namespaces
// (empty: all), per namespace and per top-level owner: a ReplicaSet or Job
// counts for its controller, such as a Deployment or CronJob. It reads running
// informers where there are any and lists otherwise; with no price set it
// reads nothing.
func (c *Core) CostSummary(ctx context.Context, clusterID string, namespaces []string) (CostSummary, error) {
	conn, err := c.conn(ctx, clusterID)
	if err != nil {
		return CostSummary{}, err
	}
	prices, source, err := c.pricesFor(clusterID)
	if err != nil {
		return CostSummary{}, err
	}
	out := CostSummary{Source: source, Currency: prices.Currency, Namespaces: []CostLine{}, Workloads: []CostLine{}, Unpriced: []string{}}
	out.Priced = prices.CPUCoreHour > 0 || prices.MemoryGiBHour > 0 || len(prices.GPUHour) > 0
	if !out.Priced {
		return out, nil
	}
	scopes, err := cache.Scopes(ctx, conn.Kube, podsGVR, true, namespaces)
	if err != nil {
		return CostSummary{}, c.apiError(clusterID, conn, err)
	}
	wanted := slices.Compact(slices.Sorted(slices.Values(namespaces)))
	if len(wanted) > 0 {
		if scopes[0] == "" {
			// With cluster-wide access only the wanted namespaces are read.
			scopes = wanted
		} else if refused := slices.DeleteFunc(slices.Clone(wanted), func(ns string) bool { return slices.Contains(scopes, ns) }); len(refused) > 0 {
			out.Notices = append(out.Notices, "No permission to list pods in "+strings.Join(refused, ", ")+": left out")
		}
	}
	t := &costTally{sums: map[costOwner]*costSum{}, gpus: map[gpuUse]int64{}}
	for _, scope := range scopes {
		if err := c.eachPod(ctx, clusterID, conn, scope, t.add); err != nil {
			return CostSummary{}, c.apiError(clusterID, conn, err)
		}
	}
	if err := c.priceGPUs(ctx, clusterID, conn, prices.GPUHour, t, &out); err != nil {
		return CostSummary{}, err
	}
	parents, err := c.costParents(ctx, clusterID, conn, scopes, t.sums, &out)
	if err != nil {
		return CostSummary{}, err
	}

	byNamespace, byOwner := map[string]*costSum{}, map[costOwner]*costSum{}
	for k, sum := range t.sums {
		if parent, ok := parents[k]; ok {
			k = parent
		}
		if byNamespace[k.namespace] == nil {
			byNamespace[k.namespace] = &costSum{}
		}
		if byOwner[k] == nil {
			byOwner[k] = &costSum{}
		}
		byNamespace[k.namespace].merge(sum)
		byOwner[k].merge(sum)
	}
	// A wanted namespace with nothing to cost may be a typo.
	for _, ns := range wanted {
		if byNamespace[ns] == nil && slices.Contains(scopes, ns) {
			out.Notices = append(out.Notices, "No running or pending pods in "+ns)
		}
	}
	for ns, sum := range byNamespace {
		out.Namespaces = append(out.Namespaces, sum.line(ns, "", prices))
	}
	for k, sum := range byOwner {
		out.Workloads = append(out.Workloads, sum.line(k.namespace, k.kind+"/"+k.name, prices))
	}
	byTotal := func(a, b CostLine) int {
		return cmp.Or(cmp.Compare(b.Total, a.Total), cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Owner, b.Owner))
	}
	slices.SortFunc(out.Namespaces, byTotal)
	slices.SortFunc(out.Workloads, byTotal)
	return out, nil
}

// priceGPUs prices the GPUs of t, taking each one's product and family from its
// node. Nodes that may not be listed leave their GPUs to "default".
func (c *Core) priceGPUs(ctx context.Context, clusterID string, conn *cluster.Conn, prices map[string]float64, t *costTally, out *CostSummary) error {
	accelerators := map[string]*resources.Accelerator{}
	for u := range t.gpus {
		if u.node != "" {
			accelerators[u.node] = nil
		}
	}
	refused := false
	if len(accelerators) > 0 {
		var convert error
		err := eachListed(ctx, c, clusterID, nodesGVR, "",
			func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
				return conn.Kube.CoreV1().Nodes().List(ctx, opts)
			},
			func(n *corev1.Node) {
				if _, wanted := accelerators[n.Name]; !wanted {
					return
				}
				u, err := nodeUnstructured(n)
				if err != nil {
					convert = err
					return
				}
				accelerators[n.Name] = resources.NodeAccelerator(u)
			})
		if convert != nil {
			return convert
		}
		if refused = apierrors.IsForbidden(err); refused {
			effect := "GPUs are not priced"
			if _, _, ok := gpuPrice(prices, nil); ok {
				effect = "the default price is used"
			}
			out.Notices = append(out.Notices, "No permission to list nodes: GPU types are unknown, so "+effect)
		} else if err != nil {
			return c.apiError(clusterID, conn, err)
		}
	}
	for u, n := range t.gpus {
		a := accelerators[u.node]
		sum := t.sums[u.owner]
		key, price, ok := gpuPrice(prices, a)
		switch {
		case ok:
			sum.addGPUs(price, n)
			sum.defaultGPU = sum.defaultGPU || strings.EqualFold(key, defaultGPUKey)
			// Mixed MIG shows in the resource name, single MIG in the product.
			// Only a key naming a MIG profile prices the slice itself.
			slice := strings.HasPrefix(u.resource, "nvidia.com/mig-") || a != nil && resources.ProductMatch(a.Product, "MIG") > 0
			sum.mig = sum.mig || slice && resources.ProductMatch(key, "MIG") == 0
		case refused && u.node != "":
			// Its type is unknown, not unpriced: the notice says so.
		case a != nil:
			out.Unpriced = append(out.Unpriced, cmp.Or(a.Product, a.Family))
		default:
			out.Unpriced = append(out.Unpriced, u.resource)
		}
	}
	slices.Sort(out.Unpriced)
	out.Unpriced = slices.Compact(out.Unpriced)
	return nil
}

// costParents maps the ReplicaSets and Jobs among owners to their controllers,
// listing each kind once per scope and only when a pod needs it. Without
// permission to list a kind, its pods stay with their direct owner.
func (c *Core) costParents(ctx context.Context, clusterID string, conn *cluster.Conn, scopes []string, owners map[costOwner]*costSum, out *CostSummary) (map[costOwner]costOwner, error) {
	need := map[string]bool{}
	for k := range owners {
		need[k.kind] = true
	}
	parents := map[costOwner]costOwner{}
	record := func(kind string, o metav1.Object) {
		k := costOwner{o.GetNamespace(), kind, o.GetName()}
		if _, wanted := owners[k]; !wanted {
			return
		}
		if ref := metav1.GetControllerOfNoCopy(o); ref != nil {
			parents[k] = costOwner{k.namespace, ref.Kind, ref.Name}
		}
	}
	// check notes a refused list of kind in scope and returns any other error.
	check := func(err error, kind, scope string) error {
		if apierrors.IsForbidden(err) {
			if scope != "" {
				kind += " in " + scope
			}
			out.Notices = append(out.Notices, "No permission to list "+kind+": their pods are not grouped under their owners")
			return nil
		}
		if err != nil {
			return c.apiError(clusterID, conn, err)
		}
		return nil
	}
	for _, scope := range scopes {
		if need["ReplicaSet"] {
			err := eachListed(ctx, c, clusterID, replicaSetsGVR, scope,
				func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
					return conn.Kube.AppsV1().ReplicaSets(scope).List(ctx, opts)
				},
				func(rs *appsv1.ReplicaSet) { record("ReplicaSet", rs) })
			if err := check(err, "ReplicaSets", scope); err != nil {
				return nil, err
			}
		}
		if need["Job"] {
			err := eachListed(ctx, c, clusterID, jobsGVR, scope,
				func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
					return conn.Kube.BatchV1().Jobs(scope).List(ctx, opts)
				},
				func(j *batchv1.Job) { record("Job", j) })
			if err := check(err, "Jobs", scope); err != nil {
				return nil, err
			}
		}
	}
	return parents, nil
}
