// Package security holds the Security Center's logic (spec §6.9): built-in
// posture checks over Kubernetes objects, suggested fixes, and the reading of
// Trivy Operator reports. It contacts nothing: core passes in the objects.
package security

import (
	"cmp"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

// Severities, most severe first.
const (
	Critical = "critical"
	High     = "high"
	Medium   = "medium"
	Low      = "low"
)

var severityRank = map[string]int{Critical: 0, High: 1, Medium: 2, Low: 3}

// The resources the checks read.
var (
	Pods                = resources.GVR{Version: "v1", Resource: "pods"}
	Deployments         = resources.GVR{Group: "apps", Version: "v1", Resource: "deployments"}
	StatefulSets        = resources.GVR{Group: "apps", Version: "v1", Resource: "statefulsets"}
	DaemonSets          = resources.GVR{Group: "apps", Version: "v1", Resource: "daemonsets"}
	ReplicaSets         = resources.GVR{Group: "apps", Version: "v1", Resource: "replicasets"}
	Jobs                = resources.GVR{Group: "batch", Version: "v1", Resource: "jobs"}
	CronJobs            = resources.GVR{Group: "batch", Version: "v1", Resource: "cronjobs"}
	ServiceAccounts     = resources.GVR{Version: "v1", Resource: "serviceaccounts"}
	Namespaces          = resources.GVR{Version: "v1", Resource: "namespaces"}
	NetworkPolicies     = resources.GVR{Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"}
	Roles               = resources.GVR{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "roles"}
	RoleBindings        = resources.GVR{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "rolebindings"}
	ClusterRoles        = resources.GVR{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"}
	ClusterRoleBindings = resources.GVR{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterrolebindings"}
)

// Resource is one kind the posture checks read.
type Resource struct {
	GVR        resources.GVR
	Namespaced bool
}

// Inputs are the kinds Scan reads.
var Inputs = []Resource{
	{Pods, true}, {Deployments, true}, {StatefulSets, true}, {DaemonSets, true}, {ReplicaSets, true},
	{Jobs, true}, {CronJobs, true}, {ServiceAccounts, true}, {Namespaces, false}, {NetworkPolicies, true},
	{Roles, true}, {RoleBindings, true}, {ClusterRoles, false}, {ClusterRoleBindings, false},
}

// CheckInfo describes one check.
type CheckInfo struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Severity string `json:"severity"`
	Why      string `json:"why"`
	// Remedy says what the suggested change does and what to check in it.
	Remedy string `json:"remedy"`
}

// Finding is one check failed by one object.
type Finding struct {
	// ID is stable across scans: check/kind/namespace/name.
	ID       string           `json:"id"`
	Check    string           `json:"check"`
	Severity string           `json:"severity"`
	Kind     string           `json:"kind"`
	Ref      stream.ObjectRef `json:"ref"`
	Title    string           `json:"title"`
}

// Checks lists every check in display order.
func Checks() []CheckInfo {
	out := make([]CheckInfo, 0, len(podChecks)+len(objectChecks))
	for _, c := range podChecks {
		out = append(out, c.CheckInfo)
	}
	for _, c := range objectChecks {
		out = append(out, c.CheckInfo)
	}
	return out
}

// Objects are the listed objects by resource. A resource that is absent could
// not be listed: checks that need it are not run.
type Objects map[resources.GVR][]*unstructured.Unstructured

// systemNamespace reports the namespaces Kubernetes itself owns, which the
// namespace-level checks leave out.
func systemNamespace(name string) bool {
	return name == "kube-system" || name == "kube-public" || name == "kube-node-lease"
}

// Scan runs every check on objs, the objects of cluster. Objects are only
// read. Findings are ordered by severity, check, namespace and name.
func Scan(cluster string, objs Objects) []Finding {
	s := &scanner{cluster: cluster, objs: objs, seen: map[string]bool{}, findings: []Finding{}}
	s.workloads()
	s.pods()
	s.objectFindings()
	slices.SortFunc(s.findings, func(a, b Finding) int {
		return cmp.Or(
			cmp.Compare(severityRank[a.Severity], severityRank[b.Severity]),
			cmp.Compare(a.Check, b.Check),
			cmp.Compare(a.Ref.Namespace, b.Ref.Namespace),
			cmp.Compare(a.Ref.Name, b.Ref.Name),
			cmp.Compare(a.ID, b.ID),
		)
	})
	return s.findings
}

type scanner struct {
	cluster  string
	objs     Objects
	seen     map[string]bool
	findings []Finding
}

// add records a finding unless one with the same ID exists.
func (s *scanner) add(info CheckInfo, severity, kind string, gvr resources.GVR, u *unstructured.Unstructured, object, detail string) {
	id := info.ID + "/" + object
	if s.seen[id] {
		return
	}
	s.seen[id] = true
	title := info.Title
	if detail != "" {
		title += ": " + detail
	}
	s.findings = append(s.findings, Finding{
		ID: id, Check: info.ID, Severity: severity, Kind: kind, Title: title,
		Ref: stream.ObjectRef{Cluster: s.cluster, GVR: gvr, Namespace: u.GetNamespace(), Name: u.GetName()},
	})
}

func objectKey(kind, namespace, name string) string {
	return kind + "/" + namespace + "/" + name
}

var workloadKinds = []struct {
	gvr  resources.GVR
	kind string
}{
	{Deployments, "Deployment"}, {StatefulSets, "StatefulSet"}, {DaemonSets, "DaemonSet"},
	{CronJobs, "CronJob"}, {Jobs, "Job"}, {ReplicaSets, "ReplicaSet"},
}

func (s *scanner) workloads() {
	_, haveCronJobs := s.objs[CronJobs]
	for _, w := range workloadKinds {
		for _, u := range s.objs[w.gvr] {
			owner := metav1.GetControllerOfNoCopy(u)
			switch {
			// A CronJob's Jobs are covered by its template.
			case w.gvr == Jobs && haveCronJobs && owner != nil && owner.Kind == "CronJob":
				continue
			// Only a ReplicaSet of its own is a workload: a Deployment's is
			// covered, and another controller's pods are read directly.
			case w.gvr == ReplicaSets && owner != nil:
				continue
			}
			s.podSpec(u, w.kind, w.gvr, objectKey(w.kind, u.GetNamespace(), u.GetName()), "")
		}
	}
}

// pods evaluates the pods no evaluated template covers: bare pods and those of
// an unknown controller, once per controller.
func (s *scanner) pods() {
	covered := map[types.UID]bool{}
	for _, gvr := range []resources.GVR{Deployments, StatefulSets, DaemonSets, Jobs} {
		for _, u := range s.objs[gvr] {
			covered[u.GetUID()] = true
		}
	}
	for _, rs := range s.objs[ReplicaSets] {
		owner := metav1.GetControllerOfNoCopy(rs)
		if owner == nil || owner.Kind == "Deployment" && covered[owner.UID] {
			covered[rs.GetUID()] = true
		}
	}
	pods := slices.Clone(s.objs[Pods])
	slices.SortFunc(pods, func(a, b *unstructured.Unstructured) int {
		return cmp.Or(cmp.Compare(a.GetNamespace(), b.GetNamespace()), cmp.Compare(a.GetName(), b.GetName()))
	})
	for _, p := range pods {
		if phase, _, _ := unstructured.NestedString(p.Object, "status", "phase"); phase == "Succeeded" || phase == "Failed" {
			continue
		}
		key, detail := objectKey("Pod", p.GetNamespace(), p.GetName()), ""
		if owner := metav1.GetControllerOfNoCopy(p); owner != nil {
			if covered[owner.UID] {
				// Debug containers are not in the template.
				s.ephemeral(p, key)
				continue
			}
			// A Node owns each of its static pods separately.
			if owner.Kind != "Node" {
				key = objectKey(owner.Kind, p.GetNamespace(), owner.Name)
				detail = "pods of " + owner.Kind + " " + owner.Name
			}
		}
		s.podSpec(p, "Pod", Pods, key, detail)
	}
}

// ephemeral checks only the debug containers of a pod whose template is
// checked for the rest.
func (s *scanner) ephemeral(u *unstructured.Unstructured, key string) {
	p, ok := typedSpec(specMap(u, "Pod"), "Pod")
	if !ok || len(p.EphemeralContainers) == 0 {
		return
	}
	only := &corev1.PodSpec{
		EphemeralContainers: p.EphemeralContainers, SecurityContext: p.SecurityContext,
		OS: p.OS, NodeSelector: p.NodeSelector,
	}
	s.check(only, u, "Pod", Pods, key, "debug container")
}

// podSpecPath is where a workload of kind keeps its pod spec, or nil.
func podSpecPath(kind string) []string {
	switch kind {
	case "Pod":
		return []string{"spec"}
	case "CronJob":
		return []string{"spec", "jobTemplate", "spec", "template", "spec"}
	case "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Job":
		return []string{"spec", "template", "spec"}
	}
	return nil
}

// specMap is the object's pod spec itself, not a copy; nil if it has none.
func specMap(u *unstructured.Unstructured, kind string) map[string]any {
	path := podSpecPath(kind)
	if path == nil {
		return nil
	}
	m := u.Object
	for _, f := range path {
		m, _ = m[f].(map[string]any)
	}
	return m
}

func (s *scanner) podSpec(u *unstructured.Unstructured, kind string, gvr resources.GVR, key, detail string) {
	if p, ok := typedSpec(specMap(u, kind), kind); ok {
		s.check(p, u, kind, gvr, key, detail)
	}
}

func (s *scanner) check(p *corev1.PodSpec, u *unstructured.Unstructured, kind string, gvr resources.GVR, key, detail string) {
	for _, c := range podChecks {
		found := c.detect(p)
		if found == "" {
			continue
		}
		if detail != "" {
			found += " (" + detail + ")"
		}
		s.add(c.CheckInfo, c.Severity, kind, gvr, u, key, found)
	}
}

func (s *scanner) objectFindings() {
	for _, c := range objectChecks {
		for _, t := range c.targets {
			for _, u := range s.objs[t.gvr] {
				found, severity, ok := c.detect(s.objs, u)
				if !ok {
					continue
				}
				if severity == "" {
					severity = c.Severity
				}
				s.add(c.CheckInfo, severity, t.kind, t.gvr, u, objectKey(t.kind, u.GetNamespace(), u.GetName()), found)
			}
		}
	}
}

func fromMap(m map[string]any, into any) bool {
	return m != nil && runtime.DefaultUnstructuredConverter.FromUnstructured(m, into) == nil
}

func list(names []string) string { return strings.Join(names, ", ") }
