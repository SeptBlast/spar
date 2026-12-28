// Package resources turns API discovery into the resource types shown in the
// UI sidebar.
package resources

import (
	"slices"
	"sort"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"

	"github.com/SeptBlast/spar/internal/apierr"
)

// GVR identifies a resource type.
type GVR struct {
	Group    string `json:"group"`
	Version  string `json:"version"`
	Resource string `json:"resource"`
}

// ToSchema converts to the apimachinery type.
func (g GVR) ToSchema() schema.GroupVersionResource {
	return schema.GroupVersionResource{Group: g.Group, Version: g.Version, Resource: g.Resource}
}

// FromSchema converts from the apimachinery type.
func FromSchema(g schema.GroupVersionResource) GVR {
	return GVR{Group: g.Group, Version: g.Version, Resource: g.Resource}
}

// ColumnHeader describes one table column.
type ColumnHeader struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// ResourceType is a discovered, listable and watchable resource type.
type ResourceType struct {
	GVR        GVR            `json:"gvr"`
	Kind       string         `json:"kind"`
	Namespaced bool           `json:"namespaced"`
	Verbs      []string       `json:"verbs"`
	Category   string         `json:"category"`
	Columns    []ColumnHeader `json:"columns"`
}

// Category names, in sidebar display order.
const (
	CatWorkloads = "Workloads"
	CatConfig    = "Config"
	CatNetwork   = "Network"
	CatStorage   = "Storage"
	CatDevice    = "Device Resources"
	CatAccess    = "Access Control"
	CatCluster   = "Cluster"
	CatCustom    = "Custom Resources"
	CatOther     = "Other"
)

var categoryOrder = []string{CatWorkloads, CatConfig, CatNetwork, CatStorage, CatDevice, CatAccess, CatCluster, CatCustom, CatOther}

// kindCategory is the single source of truth for built-in kind categories.
var kindCategory = func() map[string]string {
	groups := map[string][]string{
		CatWorkloads: {"Pod", "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Job", "CronJob", "ReplicationController"},
		CatConfig: {"ConfigMap", "Secret", "ResourceQuota", "LimitRange", "HorizontalPodAutoscaler", "PodDisruptionBudget",
			"PriorityClass", "RuntimeClass", "Lease", "MutatingWebhookConfiguration", "ValidatingWebhookConfiguration"},
		CatNetwork: {"Service", "Endpoints", "EndpointSlice", "Ingress", "IngressClass", "NetworkPolicy"},
		CatStorage: {"PersistentVolumeClaim", "PersistentVolume", "StorageClass", "VolumeAttachment", "CSIDriver", "CSINode"},
		CatAccess:  {"ServiceAccount", "Role", "RoleBinding", "ClusterRole", "ClusterRoleBinding"},
		CatCluster: {"Node", "Namespace", "Event", "CustomResourceDefinition", "APIService"},
	}
	m := map[string]string{}
	for cat, kinds := range groups {
		for _, k := range kinds {
			m[k] = cat
		}
	}
	return m
}()

// groupCategory files whole API groups, ahead of the CRD check: Gateway API
// is served by CRDs but belongs under Network, and Kubernetes Dynamic
// Resource Allocation (resource.k8s.io) is Device Resources (spec §6.4).
var groupCategory = map[string]string{
	"resource.k8s.io":           CatDevice,
	"gateway.networking.k8s.io": CatNetwork,
}

// Category returns the sidebar category for a kind. Gateway API and DRA go
// by API group; other CRDs are always Custom Resources.
func Category(group, kind string, isCRD bool) string {
	if c, ok := groupCategory[group]; ok {
		return c
	}
	if isCRD {
		return CatCustom
	}
	if c, ok := kindCategory[kind]; ok {
		return c
	}
	return CatOther
}

// Discover lists the preferred, listable and watchable resource types of the
// cluster. crds marks which (group, kind) pairs are custom resources and supplies
// their printer columns.
func Discover(d discovery.DiscoveryInterface, crds []*unstructured.Unstructured) ([]ResourceType, error) {
	lists, err := d.ServerPreferredResources()
	if err != nil && !discovery.IsGroupDiscoveryFailedError(err) {
		return nil, apierr.FromK8s(err)
	}

	crdByKind := map[schema.GroupKind]*unstructured.Unstructured{}
	for _, c := range crds {
		g, _, _ := unstructured.NestedString(c.Object, "spec", "group")
		k, _, _ := unstructured.NestedString(c.Object, "spec", "names", "kind")
		crdByKind[schema.GroupKind{Group: g, Kind: k}] = c
	}

	var out []ResourceType
	for _, l := range lists {
		if l == nil {
			continue
		}
		gv, perr := schema.ParseGroupVersion(l.GroupVersion)
		if perr != nil {
			continue
		}
		for _, r := range l.APIResources {
			if strings.Contains(r.Name, "/") || !hasVerbs(r, "list", "watch") {
				continue
			}
			gk := schema.GroupKind{Group: gv.Group, Kind: r.Kind}
			crd := crdByKind[gk]
			headers := []ColumnHeader{}
			for _, d := range ColumnsFor(gk, gv.Version, crd) {
				headers = append(headers, d.Header)
			}
			verbs := r.Verbs
			if verbs == nil {
				verbs = []string{}
			}
			out = append(out, ResourceType{
				GVR:        GVR{Group: gv.Group, Version: gv.Version, Resource: r.Name},
				Kind:       r.Kind,
				Namespaced: r.Namespaced,
				Verbs:      verbs,
				Category:   Category(gv.Group, r.Kind, crd != nil),
				Columns:    headers,
			})
		}
	}

	rank := func(c string) int { return slices.Index(categoryOrder, c) }
	sort.SliceStable(out, func(i, j int) bool {
		if ri, rj := rank(out[i].Category), rank(out[j].Category); ri != rj {
			return ri < rj
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if out[i].GVR.Group != out[j].GVR.Group {
			return out[i].GVR.Group < out[j].GVR.Group
		}
		return out[i].GVR.Version < out[j].GVR.Version
	})
	return out, nil
}

func hasVerbs(r metav1.APIResource, want ...string) bool {
	for _, w := range want {
		if !slices.Contains(r.Verbs, w) {
			return false
		}
	}
	return true
}
