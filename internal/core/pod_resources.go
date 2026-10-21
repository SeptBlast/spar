package core

import (
	"context"
	"sort"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cache"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

// podBaseResources are always listed for a pod, in this order.
var podBaseResources = []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory, corev1.ResourceEphemeralStorage}

// PodResources reports a pod's effective requests and limits (the
// scheduler's rule plus spec.overhead, as for node totals): cpu, memory,
// ephemeral-storage, then each accelerator resource by name, MIG profiles
// on their own lines in unit "slices". A limit is unbounded (empty Limits,
// LimitUnbounded) when a contributing container sets none. The pod comes
// from a running, synced informer when there is one, else from a Get over
// the existing connection; nothing dials.
func (c *Core) PodResources(ctx context.Context, ref stream.ObjectRef) (ResourceSummary, error) {
	conn, err := c.conn(ctx, ref.Cluster)
	if err != nil {
		return ResourceSummary{}, err
	}
	pod := c.cachedPod(ref)
	if pod == nil {
		pod, err = conn.Kube.CoreV1().Pods(ref.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
		if err != nil {
			return ResourceSummary{}, apierr.FromK8s(err)
		}
	}
	return podSummary(pod), nil
}

// cachedPod reads the pod from an informer that is already synced, or nil.
func (c *Core) cachedPod(ref stream.ObjectRef) *corev1.Pod {
	if c.cache == nil {
		return nil
	}
	obj, ok := c.cache.Peek(cache.Key{Cluster: ref.Cluster, GVR: ref.GVR, Namespace: ref.Namespace}, ref.Namespace+"/"+ref.Name)
	if !ok {
		return nil
	}
	u, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return nil
	}
	var p corev1.Pod
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &p); err != nil {
		return nil
	}
	return &p
}

func podSummary(p *corev1.Pod) ResourceSummary {
	req, lim := podRequests(p), podLimits(p)
	unbounded := unboundedLimits(p)
	set := map[corev1.ResourceName]bool{}
	for _, l := range []corev1.ResourceList{req, lim} {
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
	names := append(append([]corev1.ResourceName{}, podBaseResources...), acc...)

	sum := ResourceSummary{Lines: make([]ResourceLine, 0, len(names))}
	for _, n := range names {
		l := ResourceLine{Name: string(n), Unit: unitOf(n)}
		if q, ok := req[n]; ok {
			l.Requested = q.String()
		}
		if unbounded[n] {
			l.LimitUnbounded = true
		} else if q, ok := lim[n]; ok {
			l.Limits = q.String()
		}
		sum.Lines = append(sum.Lines, l)
	}
	return sum
}

// unboundedLimits reports, per resource, whether some contributing
// container sets no limit. Every container contributes to cpu, memory and
// ephemeral-storage (it may use them without a request); a container
// contributes to another resource when it requests or limits it.
func unboundedLimits(p *corev1.Pod) map[corev1.ResourceName]bool {
	all := append(append([]corev1.Container{}, p.Spec.InitContainers...), p.Spec.Containers...)
	names := map[corev1.ResourceName]bool{}
	for _, n := range podBaseResources {
		names[n] = true
	}
	for _, c := range all {
		for k := range c.Resources.Requests {
			names[k] = true
		}
		for k := range c.Resources.Limits {
			names[k] = true
		}
	}
	out := map[corev1.ResourceName]bool{}
	for n := range names {
		base := n == corev1.ResourceCPU || n == corev1.ResourceMemory || n == corev1.ResourceEphemeralStorage
		for _, c := range all {
			_, hasReq := c.Resources.Requests[n]
			_, hasLim := c.Resources.Limits[n]
			if (base || hasReq) && !hasLim {
				out[n] = true
				break
			}
		}
	}
	return out
}
