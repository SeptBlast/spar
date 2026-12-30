// Package stream holds the pure building blocks of the subscription hub:
// turning objects into table rows, filtering rows per query, and coalescing
// bursts of changes into batches.
package stream

import (
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/resources"
)

// Query describes what a subscription wants to see.
type Query struct {
	Clusters      []string      `json:"clusters"`
	GVR           resources.GVR `json:"gvr"`
	Namespaces    []string      `json:"namespaces"`
	LabelSelector string        `json:"labelSelector"`
	Search        string        `json:"search"`
}

// Row is one table row delivered to the UI. Key is Cluster + "/" + UID.
type Row struct {
	Key             string            `json:"key"`
	UID             string            `json:"uid"`
	Cluster         string            `json:"cluster"`
	Namespace       string            `json:"namespace"`
	Name            string            `json:"name"`
	ResourceVersion string            `json:"resourceVersion"`
	Cells           []string          `json:"cells"`
	Status          string            `json:"status"`
	CreatedAt       time.Time         `json:"createdAt"`
	Labels          map[string]string `json:"labels"`
	// Accelerator is set for Node rows that carry an accelerator only.
	Accelerator *resources.Accelerator `json:"accelerator,omitempty"`
	// Containers is set for Pod rows only: init containers first, in spec order.
	Containers []resources.ContainerState `json:"containers,omitempty"`
	// Owner is the controller owner reference, when there is one.
	Owner *resources.OwnerLink `json:"owner,omitempty"`
	// Warning is why a Pod row shows the ⚠ marker ("" for none).
	Warning string `json:"warning,omitempty"`
	// NotReadySince is when a running or pending Pod's Ready condition turned
	// False (RFC 3339); the UI warns once it is more than five minutes old.
	NotReadySince string `json:"notReadySince,omitempty"`
	// MirrorUID is a static pod's config hash, which the kubelet's events
	// carry instead of the mirror pod's UID.
	MirrorUID string `json:"mirrorUid,omitempty"`
}

// BuildRow converts obj into a Row for the given cluster. obj may be a
// *unstructured.Unstructured or a *metav1.PartialObjectMetadata (converted to
// unstructured first); any other type yields a Row with only Cluster set.
// Cells and Labels are always non-nil so they encode as [] and {}.
func BuildRow(cluster string, obj runtime.Object, cols []resources.ColumnDef) Row {
	row := Row{Cluster: cluster, Cells: []string{}, Labels: map[string]string{}}
	var u *unstructured.Unstructured
	switch o := obj.(type) {
	case *unstructured.Unstructured:
		u = o
	case *metav1.PartialObjectMetadata:
		m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(o)
		if err != nil {
			return row
		}
		u = &unstructured.Unstructured{Object: m}
	default:
		return row
	}
	if u == nil {
		return row
	}
	row.UID = string(u.GetUID())
	row.Key = cluster + "/" + row.UID
	row.Namespace = u.GetNamespace()
	row.Name = u.GetName()
	row.ResourceVersion = u.GetResourceVersion()
	row.CreatedAt = u.GetCreationTimestamp().Time
	for k, v := range u.GetLabels() {
		row.Labels[k] = v
	}
	for _, c := range cols {
		row.Cells = append(row.Cells, c.Value(u))
	}
	row.Status = resources.Status(u)
	row.Owner = resources.ControllerOwner(u)
	if u.GroupVersionKind().Group == "" {
		switch u.GetKind() {
		case "Node":
			row.Accelerator = resources.NodeAccelerator(u)
		case "Pod":
			row.Containers = resources.PodContainers(u)
			row.Warning = resources.PodWarning(u)
			row.NotReadySince = resources.PodNotReadySince(u)
			row.MirrorUID = u.GetAnnotations()[corev1.MirrorPodAnnotationKey]
		}
	}
	return row
}

// Matcher compiles q into a row predicate. An unparsable label selector is an
// apierr.Invalid error. An empty namespace set matches all; a non-empty one
// applies only to namespaced rows. Search is a case-insensitive substring match
// over name, namespace, "k=v" labels and every cell.
func Matcher(q Query) (func(Row) bool, error) {
	sel, err := labels.Parse(q.LabelSelector)
	if err != nil {
		return nil, apierr.New(apierr.Invalid, "%s", err.Error())
	}
	nss := make(map[string]struct{}, len(q.Namespaces))
	for _, n := range q.Namespaces {
		nss[n] = struct{}{}
	}
	needle := strings.ToLower(q.Search)
	return func(r Row) bool {
		if len(nss) > 0 && r.Namespace != "" {
			if _, ok := nss[r.Namespace]; !ok {
				return false
			}
		}
		if !sel.Matches(labels.Set(r.Labels)) {
			return false
		}
		if needle == "" {
			return true
		}
		has := func(s string) bool { return strings.Contains(strings.ToLower(s), needle) }
		if has(r.Name) || has(r.Namespace) {
			return true
		}
		for k, v := range r.Labels {
			if has(k + "=" + v) {
				return true
			}
		}
		for _, c := range r.Cells {
			if has(c) {
				return true
			}
		}
		return false
	}, nil
}
