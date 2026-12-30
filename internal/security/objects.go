package security

import (
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/SeptBlast/spar/internal/resources"
)

const (
	clusterAdmin = "cluster-admin"
	// psaLabels prefix the Pod Security Admission labels of a namespace.
	psaLabels = "pod-security.kubernetes.io/"
	// bootstrappingLabel marks the RBAC objects the API server creates.
	bootstrappingLabel = "kubernetes.io/bootstrapping"
	denyPolicyName     = "default-deny"
)

type target struct {
	gvr  resources.GVR
	kind string
}

// objectCheck is a check of one object, not of a pod spec.
type objectCheck struct {
	CheckInfo
	targets []target
	// detect reports whether u fails. A severity "" is the check's own.
	detect func(objs Objects, u *unstructured.Unstructured) (detail, severity string, failed bool)
	// fix changes u in place, or returns a new object to create.
	fix func(u *unstructured.Unstructured) *unstructured.Unstructured
}

// defaultRBAC reports roles Kubernetes manages or computes itself.
func defaultRBAC(u *unstructured.Unstructured) bool {
	_, bootstrap := u.GetLabels()[bootstrappingLabel]
	return bootstrap || strings.HasPrefix(u.GetName(), "system:") || u.Object["aggregationRule"] != nil
}

// wildcard reports a value of a rule field that grants more than named
// things: "*" itself, or, for resources, any such as "*/scale".
func wildcard(field, value string) bool {
	return value == "*" || field == "resources" && strings.Contains(value, "*")
}

// ruleFields are the fields of a rule that may hold a wildcard, with the
// narrower values a fix suggests in its place.
var ruleFields = []struct {
	name   string
	narrow []any
}{
	{"verbs", []any{"get", "list", "watch"}},
	{"resources", []any{placeholderResources}},
	{"apiGroups", []any{placeholderAPIGroup}},
	{"nonResourceURLs", []any{placeholderURL}},
}

// wildcards names the fields of u's rules that hold a wildcard.
func wildcards(u *unstructured.Unstructured) []string {
	rules, _ := u.Object["rules"].([]any)
	var out []string
	for _, f := range ruleFields {
		if slices.ContainsFunc(rules, func(r any) bool {
			rule, _ := r.(map[string]any)
			values, _ := rule[f.name].([]any)
			return slices.ContainsFunc(values, func(v any) bool {
				s, _ := v.(string)
				return wildcard(f.name, s)
			})
		}) {
			out = append(out, f.name)
		}
	}
	return out
}

func narrowRules(u *unstructured.Unstructured) {
	rules, _ := u.Object["rules"].([]any)
	for _, v := range rules {
		rule, ok := v.(map[string]any)
		if !ok {
			continue
		}
		for _, f := range ruleFields {
			values, _ := rule[f.name].([]any)
			kept := slices.DeleteFunc(slices.Clone(values), func(v any) bool {
				s, _ := v.(string)
				return wildcard(f.name, s)
			})
			if len(kept) == len(values) {
				continue
			}
			// "*" covers whatever else was listed.
			if slices.Contains(values, any("*")) {
				kept = nil
			}
			rule[f.name] = append(kept, f.narrow...)
		}
	}
}

// The control plane's own identities. Other "system:" names are not: among
// them are anonymous and authenticated callers, every ServiceAccount, and the
// nodes and kube-proxy, which run on every machine of the cluster.
var (
	systemGroups = []string{"system:masters"}
	systemUsers  = []string{"system:apiserver", "system:kube-apiserver", "system:kube-controller-manager", "system:kube-scheduler"}
)

// providerAdmins are the cluster-admin bindings a provider makes for itself:
// only that subject in the binding of that name is exempt.
var providerAdmins = map[string]struct{ kind, name string }{
	"eks:addon-cluster-admin": {"User", "eks:addon-manager"},
	"kubeadm:cluster-admins":  {"Group", "kubeadm:cluster-admins"},
}

// aksBinding is AKS's own binding. Its subjects are real admin accounts with
// generic names, so it is reported, with a note.
const aksBinding = "aks-cluster-admin-binding"

// systemSubject reports a subject of binding that is the cluster's own.
func systemSubject(binding *unstructured.Unstructured, subject any) bool {
	s, _ := subject.(map[string]any)
	name, _ := s["name"].(string)
	if own, ok := providerAdmins[binding.GetName()]; ok && binding.GetNamespace() == "" && s["kind"] == own.kind && name == own.name {
		return true
	}
	switch s["kind"] {
	case "ServiceAccount":
		return s["namespace"] == metav1.NamespaceSystem
	case "Group":
		return slices.Contains(systemGroups, name)
	case "User":
		return slices.Contains(systemUsers, name) || strings.HasPrefix(name, "system:serviceaccount:kube-system:")
	}
	return false
}

func adminSubjects(u *unstructured.Unstructured) []string {
	if kind, _, _ := unstructured.NestedString(u.Object, "roleRef", "kind"); kind != "ClusterRole" {
		return nil
	}
	if name, _, _ := unstructured.NestedString(u.Object, "roleRef", "name"); name != clusterAdmin {
		return nil
	}
	subjects, _ := u.Object["subjects"].([]any)
	var out []string
	for _, v := range subjects {
		if systemSubject(u, v) {
			continue
		}
		s, _ := v.(map[string]any)
		kind, _ := s["kind"].(string)
		name, _ := s["name"].(string)
		if ns, _ := s["namespace"].(string); ns != "" {
			name = ns + "/" + name
		}
		out = append(out, kind+" "+name)
	}
	return out
}

// liveNamespace reports a namespace the namespace-level checks apply to.
func liveNamespace(u *unstructured.Unstructured) bool {
	phase, _, _ := unstructured.NestedString(u.Object, "status", "phase")
	return !systemNamespace(u.GetName()) && phase != string(corev1.NamespaceTerminating) && u.GetDeletionTimestamp() == nil
}

// denyAll is a NetworkPolicy that denies every connection in namespace.
func denyAll(namespace string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "networking.k8s.io/v1",
		"kind":       "NetworkPolicy",
		"metadata":   map[string]any{"name": denyPolicyName, "namespace": namespace},
		"spec":       map[string]any{"podSelector": map[string]any{}, "policyTypes": []any{"Ingress", "Egress"}},
	}}
}

var objectChecks = []objectCheck{
	{
		CheckInfo: CheckInfo{ID: "wildcard-rbac", Title: "Wildcard RBAC rule", Severity: High,
			Why:    "A * grants everything, including resources added later: far more than the holder needs.",
			Remedy: "Narrows the wildcards. Replace the placeholders for resources, API groups and URLs, and the verbs, with what the holder uses, or it loses access."},
		targets: []target{{Roles, "Role"}, {ClusterRoles, "ClusterRole"}},
		detect: func(_ Objects, u *unstructured.Unstructured) (string, string, bool) {
			if defaultRBAC(u) {
				return "", "", false
			}
			w := wildcards(u)
			return list(w), "", len(w) > 0
		},
		fix: func(u *unstructured.Unstructured) *unstructured.Unstructured {
			narrowRules(u)
			return nil
		},
	},
	{
		CheckInfo: CheckInfo{ID: "cluster-admin-binding", Title: "Bound to cluster-admin", Severity: Critical,
			Why:    "cluster-admin allows everything; whoever controls the subject controls the cluster (or, for a RoleBinding, the namespace).",
			Remedy: "Removes the non-system subjects. Bind them to a role with only the access they need."},
		targets: []target{{ClusterRoleBindings, "ClusterRoleBinding"}, {RoleBindings, "RoleBinding"}},
		detect: func(_ Objects, u *unstructured.Unstructured) (string, string, bool) {
			s := adminSubjects(u)
			severity := ""
			if u.GetNamespace() != "" {
				severity = High
			}
			detail := list(s)
			if u.GetName() == aksBinding && u.GetNamespace() == "" {
				detail += " (made by AKS for its admin accounts: check who can get them before removing)"
			}
			return detail, severity, len(s) > 0
		},
		fix: func(u *unstructured.Unstructured) *unstructured.Unstructured {
			subjects, _ := u.Object["subjects"].([]any)
			u.Object["subjects"] = slices.DeleteFunc(subjects, func(s any) bool { return !systemSubject(u, s) })
			return nil
		},
	},
	{
		CheckInfo: CheckInfo{ID: "default-sa-token", Title: "Default ServiceAccount mounts its token", Severity: Low,
			Why:    "Every pod that names no ServiceAccount gets this token; any permission granted to it reaches all of them.",
			Remedy: "Turns token mounting off. Pods that call the API should use their own ServiceAccount."},
		targets: []target{{ServiceAccounts, "ServiceAccount"}},
		detect: func(_ Objects, u *unstructured.Unstructured) (string, string, bool) {
			mounted := u.GetName() == "default" && !systemNamespace(u.GetNamespace()) && u.Object["automountServiceAccountToken"] != false
			return "", "", mounted
		},
		fix: func(u *unstructured.Unstructured) *unstructured.Unstructured {
			u.Object["automountServiceAccountToken"] = false
			return nil
		},
	},
	{
		CheckInfo: CheckInfo{ID: "no-network-policy", Title: "Namespace without a NetworkPolicy", Severity: Medium,
			Why:    "Without a NetworkPolicy any pod in the cluster can connect to the pods of this namespace.",
			Remedy: "A new default-deny policy. It blocks all traffic, DNS included: add allow rules before creating it."},
		targets: []target{{Namespaces, "Namespace"}},
		detect: func(objs Objects, u *unstructured.Unstructured) (string, string, bool) {
			policies, listed := objs[NetworkPolicies]
			covered := slices.ContainsFunc(policies, func(p *unstructured.Unstructured) bool { return p.GetNamespace() == u.GetName() })
			return "", "", listed && !covered && liveNamespace(u)
		},
		fix: func(u *unstructured.Unstructured) *unstructured.Unstructured { return denyAll(u.GetName()) },
	},
	{
		CheckInfo: CheckInfo{ID: "pod-security", Title: "Pod Security Admission not enforced", Severity: Medium,
			Why:    "Without an enforced Pod Security level the namespace accepts privileged pods.",
			Remedy: "Enforces the baseline level and warns on restricted. Running pods are not evicted; new ones that break it are refused."},
		targets: []target{{Namespaces, "Namespace"}},
		detect: func(_ Objects, u *unstructured.Unstructured) (string, string, bool) {
			labels := u.GetLabels()
			enforce := labels[psaLabels+"enforce"]
			if !liveNamespace(u) || (enforce != "" && enforce != "privileged") {
				return "", "", false
			}
			level := func(mode string) string {
				if v := labels[psaLabels+mode]; v != "" {
					return v
				}
				return "unset"
			}
			return "enforce " + level("enforce") + ", warn " + level("warn") + ", audit " + level("audit"), "", true
		},
		fix: func(u *unstructured.Unstructured) *unstructured.Unstructured {
			labels := u.GetLabels()
			if labels == nil {
				labels = map[string]string{}
			}
			labels[psaLabels+"enforce"] = "baseline"
			if labels[psaLabels+"warn"] == "" {
				labels[psaLabels+"warn"] = "restricted"
			}
			u.SetLabels(labels)
			return nil
		},
	},
}
