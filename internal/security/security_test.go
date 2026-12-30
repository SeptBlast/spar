package security

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/SeptBlast/spar/internal/resources"
)

func obj(t *testing.T, doc string) *unstructured.Unstructured {
	t.Helper()
	// Through JSON, as the API machinery decodes: numbers are int64.
	b, err := yaml.YAMLToJSON([]byte(doc))
	require.NoError(t, err)
	u := &unstructured.Unstructured{}
	require.NoError(t, u.UnmarshalJSON(b))
	return u
}

// goodContainer passes every container check.
const goodContainer = `
      - name: app
        image: registry:5000/app:1.2.3
        resources: {limits: {cpu: 100m, memory: 64Mi}}
        securityContext: {runAsNonRoot: true, allowPrivilegeEscalation: false}
        livenessProbe: {tcpSocket: {port: 80}}
        readinessProbe: {tcpSocket: {port: 80}}`

func deployment(t *testing.T, podSpec string) *unstructured.Unstructured {
	t.Helper()
	return obj(t, `
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: shop, uid: dep}
spec:
  template:
    spec:`+podSpec)
}

func checksOf(findings []Finding) []string {
	out := []string{}
	for _, f := range findings {
		out = append(out, f.Check)
	}
	slices.Sort(out)
	return out
}

func toYAML(t *testing.T, u *unstructured.Unstructured) string {
	t.Helper()
	b, err := yaml.Marshal(u.Object)
	require.NoError(t, err)
	return string(b)
}

// diff is the lines of the two YAML documents that are only in one of them.
func diff(before, after string) (removed, added []string) {
	count := map[string]int{}
	for _, l := range strings.Split(before, "\n") {
		count[strings.TrimSpace(l)]++
	}
	for _, l := range strings.Split(after, "\n") {
		l = strings.TrimSpace(l)
		if count[l] > 0 {
			count[l]--
		} else {
			added = append(added, l)
		}
	}
	for l, n := range count {
		for range n {
			removed = append(removed, l)
		}
	}
	return removed, added
}

func TestPodChecks(t *testing.T) {
	good := "\n      containers:" + goodContainer
	// with returns good's container with one line replaced or appended.
	with := func(old, replacement string) string {
		require.Contains(t, good, old)
		return strings.Replace(good, old, replacement, 1)
	}
	cases := []struct {
		check, severity, bad string
		detail               string
		added, removed       []string
	}{
		{
			check: "privileged", severity: Critical, detail: "app",
			bad:     with("securityContext: {", "securityContext: {privileged: true, "),
			added:   []string{"privileged: false"},
			removed: []string{"privileged: true"},
		},
		{
			check: "run-as-root", severity: Medium, detail: "app",
			bad:   with("runAsNonRoot: true, ", ""),
			added: []string{"runAsNonRoot: true"},
		},
		{
			check: "run-as-root", severity: Medium, detail: "app",
			bad:     with("runAsNonRoot: true, ", "runAsNonRoot: true, runAsUser: 0, "),
			added:   []string{"runAsUser: 10001"},
			removed: []string{"runAsUser: 0"},
		},
		{
			check: "privilege-escalation", severity: Medium, detail: "app",
			bad:     with("allowPrivilegeEscalation: false", "allowPrivilegeEscalation: true"),
			added:   []string{"allowPrivilegeEscalation: false"},
			removed: []string{"allowPrivilegeEscalation: true"},
		},
		{
			check: "host-path", severity: High, detail: "/var/run",
			bad:     good + "\n      volumes:\n      - {name: sock, hostPath: {path: /var/run}}",
			added:   []string{"- emptyDir: {}"},
			removed: []string{"path: /var/run"},
		},
		{check: "host-network", severity: High, detail: "hostNetwork", bad: good + "\n      hostNetwork: true", removed: []string{"hostNetwork: true"}},
		{check: "host-pid", severity: High, detail: "hostPID", bad: good + "\n      hostPID: true", removed: []string{"hostPID: true"}},
		{check: "host-ipc", severity: High, detail: "hostIPC", bad: good + "\n      hostIPC: true", removed: []string{"hostIPC: true"}},
		{
			check: "missing-limits", severity: Low, detail: "app",
			bad:   with("resources: {limits: {cpu: 100m, memory: 64Mi}}", "resources: {limits: {cpu: 100m}, requests: {memory: 32Mi}}"),
			added: []string{"memory: 32Mi"},
		},
		{
			check: "latest-tag", severity: Low, detail: "app",
			bad:     with("app:1.2.3", "app:latest"),
			added:   []string{"- image: registry:5000/app:REPLACE_WITH_VERSION"},
			removed: []string{"- image: registry:5000/app:latest"},
		},
		{
			check: "latest-tag", severity: Low, detail: "app",
			bad:   with("app:1.2.3", "app"),
			added: []string{"- image: registry:5000/app:REPLACE_WITH_VERSION"},
		},
		{
			check: "missing-probes", severity: Low, detail: "app",
			bad:   with("\n        readinessProbe: {tcpSocket: {port: 80}}", "\n        ports: [{containerPort: 9000}]"),
			added: []string{"readinessProbe:", "port: 9000"},
		},
		{
			check: "secret-env", severity: Medium, detail: "app (Secret db.creds)",
			bad: good + `
        env:
        - {name: PASSWORD, valueFrom: {secretKeyRef: {name: db.creds, key: password}}}
        - {name: MODE, value: fast}
        envFrom:
        - {secretRef: {name: db.creds}}`,
			added:   []string{"secretName: db.creds", "- mountPath: /var/run/secrets/app/db.creds", "name: secret-db-creds", "readOnly: true"},
			removed: []string{"secretKeyRef:", "- secretRef:"},
		},
	}
	clean := deployment(t, good)
	require.Empty(t, Scan("c", Objects{Deployments: {clean}}))
	for i, tc := range cases {
		t.Run(fmt.Sprintf("%s/%d", tc.check, i), func(t *testing.T) {
			u := deployment(t, tc.bad)
			before := toYAML(t, u)

			found := Scan("c", Objects{Deployments: {u}})
			require.Equal(t, []string{tc.check}, checksOf(found))
			f := found[0]
			assert.Equal(t, tc.severity, f.Severity)
			assert.Equal(t, tc.check+"/Deployment/shop/web", f.ID)
			assert.Equal(t, "Deployment", f.Kind)
			assert.Equal(t, "web", f.Ref.Name)
			assert.Equal(t, Deployments, f.Ref.GVR)
			assert.Contains(t, f.Title, tc.detail)
			_, ok := Fix(tc.check, clean)
			assert.False(t, ok, "nothing to fix on a passing object")

			s, ok := Fix(tc.check, u)
			require.True(t, ok)
			assert.True(t, s.Editable)
			assert.False(t, s.Created)
			assert.Equal(t, before, toYAML(t, u), "Fix must not modify the object")
			assert.Empty(t, Scan("c", Objects{Deployments: {s.Object}}), "the fixed object passes")
			removed, added := diff(before, toYAML(t, s.Object))
			for _, l := range tc.added {
				assert.Contains(t, added, l)
			}
			for _, l := range tc.removed {
				assert.Contains(t, removed, l)
			}
		})
	}
}

func TestPodChecksExemptions(t *testing.T) {
	for name, spec := range map[string]string{
		"a digest pins the image": "\n      containers:" + strings.Replace(goodContainer, "app:1.2.3", "app@sha256:abc", 1),
		"pod-level non-root": "\n      securityContext: {runAsUser: 1000}\n      containers:" +
			strings.Replace(goodContainer, "runAsNonRoot: true, ", "", 1),
		"a batch pod needs no probes": "\n      restartPolicy: Never\n      containers:" + strings.Replace(
			strings.Replace(goodContainer, "\n        livenessProbe: {tcpSocket: {port: 80}}", "", 1),
			"\n        readinessProbe: {tcpSocket: {port: 80}}", "", 1),
		"windows has no root or escalation": "\n      os: {name: windows}\n      containers:" + strings.Replace(
			goodContainer, "securityContext: {runAsNonRoot: true, allowPrivilegeEscalation: false}", "securityContext: {}", 1),
	} {
		assert.Empty(t, Scan("c", Objects{Deployments: {deployment(t, spec)}}), name)
	}
	// Init containers are checked, but need no limits or probes.
	u := deployment(t, "\n      initContainers:\n      - {name: init, image: busybox, securityContext: {privileged: true, runAsNonRoot: true}}\n      containers:"+goodContainer)
	assert.Equal(t, []string{"latest-tag", "privilege-escalation", "privileged"}, checksOf(Scan("c", Objects{Deployments: {u}})))
	s, ok := Fix("privilege-escalation", u)
	require.True(t, ok)
	// The API server refuses allowPrivilegeEscalation false with privileged.
	assert.Equal(t, []string{"latest-tag"}, checksOf(Scan("c", Objects{Deployments: {s.Object}})))
}

func owned(t *testing.T, kind, name, uid, ownerKind, ownerName, ownerUID string) *unstructured.Unstructured {
	t.Helper()
	spec := "{containers: [{name: app, image: app}]}"
	var body string
	switch kind {
	case "Pod":
		body = "spec: " + spec
	case "CronJob":
		body = "spec: {jobTemplate: {spec: {template: {spec: " + spec + "}}}}"
	default:
		body = "spec: {template: {spec: " + spec + "}}"
	}
	owner := ""
	if ownerKind != "" {
		owner = fmt.Sprintf(", ownerReferences: [{apiVersion: v1, kind: %s, name: %s, uid: %s, controller: true}]", ownerKind, ownerName, ownerUID)
	}
	return obj(t, fmt.Sprintf("apiVersion: v1\nkind: %s\nmetadata: {name: %s, namespace: ns, uid: %s%s}\n%s", kind, name, uid, owner, body))
}

// Replicas are never reported one by one.
func TestWorkloadOwnership(t *testing.T) {
	objs := Objects{
		Deployments: {owned(t, "Deployment", "web", "d", "", "", "")},
		ReplicaSets: {
			owned(t, "ReplicaSet", "web-1", "rs1", "Deployment", "web", "d"),
			owned(t, "ReplicaSet", "solo", "rs2", "", "", ""),
			owned(t, "ReplicaSet", "canary-1", "rs3", "Rollout", "canary", "ro"),
		},
		StatefulSets: {owned(t, "StatefulSet", "db", "s", "", "", "")},
		DaemonSets:   {owned(t, "DaemonSet", "agent", "ds", "", "", "")},
		CronJobs:     {owned(t, "CronJob", "nightly", "cj", "", "", "")},
		Jobs: {
			owned(t, "Job", "nightly-1", "j1", "CronJob", "nightly", "cj"),
			owned(t, "Job", "once", "j2", "", "", ""),
		},
		Pods: {
			owned(t, "Pod", "web-1-a", "p1", "ReplicaSet", "web-1", "rs1"),
			owned(t, "Pod", "solo-a", "p2", "ReplicaSet", "solo", "rs2"),
			owned(t, "Pod", "canary-1-b", "p3", "ReplicaSet", "canary-1", "rs3"),
			owned(t, "Pod", "canary-1-a", "p4", "ReplicaSet", "canary-1", "rs3"),
			owned(t, "Pod", "db-0", "p5", "StatefulSet", "db", "s"),
			owned(t, "Pod", "agent-a", "p6", "DaemonSet", "agent", "ds"),
			owned(t, "Pod", "nightly-1-a", "p7", "Job", "nightly-1", "j1"),
			owned(t, "Pod", "once-a", "p8", "Job", "once", "j2"),
			owned(t, "Pod", "bare", "p9", "", "", ""),
			owned(t, "Pod", "static-a", "p10", "Node", "n1", "node"),
			owned(t, "Pod", "static-b", "p11", "Node", "n1", "node"),
			obj(t, "apiVersion: v1\nkind: Pod\nmetadata: {name: done, namespace: ns}\nspec: {containers: [{name: a, image: a}]}\nstatus: {phase: Succeeded}"),
		},
	}
	var got []string
	for _, f := range Scan("c", objs) {
		if f.Check == "latest-tag" {
			got = append(got, strings.TrimPrefix(f.ID, "latest-tag/")+" -> "+f.Ref.Name)
		}
	}
	assert.ElementsMatch(t, []string{
		"Deployment/ns/web -> web",
		"ReplicaSet/ns/solo -> solo",
		"StatefulSet/ns/db -> db",
		"DaemonSet/ns/agent -> agent",
		"CronJob/ns/nightly -> nightly",
		"Job/ns/once -> once",
		"ReplicaSet/ns/canary-1 -> canary-1-a",
		"Pod/ns/bare -> bare",
		"Pod/ns/static-a -> static-a",
		"Pod/ns/static-b -> static-b",
	}, got)

	// Without the owners' lists the pods are read directly, once per owner.
	got = nil
	for _, f := range Scan("c", Objects{Pods: objs[Pods]}) {
		if f.Check == "latest-tag" && strings.HasPrefix(f.ID, "latest-tag/ReplicaSet/ns/canary-1") {
			got = append(got, f.Ref.Name)
		}
	}
	assert.Equal(t, []string{"canary-1-a"}, got)

	for kind, editable := range map[string]bool{"Pod": false, "Job": false, "CronJob": true} {
		s, ok := Fix("latest-tag", owned(t, kind, "x", "x", "", "", ""))
		require.True(t, ok, kind)
		assert.Equal(t, editable, s.Editable, kind)
		assert.Contains(t, toYAML(t, s.Object), "app:REPLACE_WITH_VERSION", kind)
	}
}

func TestObjectChecks(t *testing.T) {
	ns := func(name, labels, phase string) string {
		return fmt.Sprintf("apiVersion: v1\nkind: Namespace\nmetadata: {name: %s, labels: {%s}}\nstatus: {phase: %s}", name, labels, phase)
	}
	const enforced = "pod-security.kubernetes.io/enforce: restricted"
	role := func(kind, name, labels, rule string) string {
		return fmt.Sprintf("apiVersion: rbac.authorization.k8s.io/v1\nkind: %s\nmetadata: {name: %s, labels: {%s}}\nrules:\n- %s", kind, name, labels, rule)
	}
	binding := func(kind, namespace, roleName, subjects string) string {
		return fmt.Sprintf("apiVersion: rbac.authorization.k8s.io/v1\nkind: %s\nmetadata: {name: b, namespace: %q}\nroleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: %s}\nsubjects: [%s]", kind, namespace, roleName, subjects)
	}
	sa := func(name, namespace, extra string) string {
		return fmt.Sprintf("apiVersion: v1\nkind: ServiceAccount\nmetadata: {name: %s, namespace: %s}\n%s", name, namespace, extra)
	}
	const (
		wild   = `{apiGroups: ["*"], resources: ["*"], verbs: ["*"]}`
		narrow = `{apiGroups: [""], resources: [pods], verbs: [get]}`
		human  = `{kind: User, name: jane}, {kind: Group, name: "system:masters"}, {kind: ServiceAccount, name: ci, namespace: build}`
		system = `{kind: Group, name: "system:masters"}, {kind: ServiceAccount, name: tiller, namespace: kube-system}`
	)
	cases := []struct {
		name, check, severity string
		gvr                   resources.GVR
		bad                   string
		good                  []string
		added, removed        []string
	}{
		{
			name: "cluster role", check: "wildcard-rbac", severity: High, gvr: ClusterRoles,
			bad: role("ClusterRole", "ops", "", wild),
			good: []string{
				role("ClusterRole", "ops", "", narrow),
				role("ClusterRole", "cluster-admin", "kubernetes.io/bootstrapping: rbac-defaults", wild),
				role("ClusterRole", "system:x", "", wild),
				role("ClusterRole", "agg", "", wild) + "\naggregationRule: {}",
			},
			added: []string{"- REPLACE_WITH_RESOURCES", "- watch"}, removed: []string{"- '*'"},
		},
		{
			name: "role", check: "wildcard-rbac", severity: High, gvr: Roles,
			bad: role("Role", "ops", "", `{apiGroups: [""], resources: [pods], verbs: ["*"]}`), good: []string{role("Role", "ops", "", narrow)},
			added: []string{"- list"}, removed: []string{"- '*'"},
		},
		{
			name: "cluster binding", check: "cluster-admin-binding", severity: Critical, gvr: ClusterRoleBindings,
			bad:     binding("ClusterRoleBinding", "", "cluster-admin", human),
			good:    []string{binding("ClusterRoleBinding", "", "cluster-admin", system), binding("ClusterRoleBinding", "", "view", human)},
			removed: []string{"name: jane", "name: ci"},
		},
		{
			name: "role binding", check: "cluster-admin-binding", severity: High, gvr: RoleBindings,
			bad:     binding("RoleBinding", "ns", "cluster-admin", `{kind: User, name: jane}`),
			good:    []string{binding("RoleBinding", "ns", "admin", human)},
			added:   []string{"subjects: []"},
			removed: []string{"name: jane"},
		},
		{
			name: "default sa", check: "default-sa-token", severity: Low, gvr: ServiceAccounts,
			bad: sa("default", "shop", ""),
			good: []string{
				sa("default", "shop", "automountServiceAccountToken: false"),
				sa("builder", "shop", ""),
				sa("default", "kube-system", ""),
			},
			added: []string{"automountServiceAccountToken: false"},
		},
		{
			name: "psa unset", check: "pod-security", severity: Medium, gvr: Namespaces,
			bad: ns("shop", "", "Active"),
			good: []string{
				ns("shop", enforced, "Active"),
				ns("kube-system", "", "Active"),
				ns("shop", "", "Terminating"),
			},
			added: []string{"pod-security.kubernetes.io/enforce: baseline", "pod-security.kubernetes.io/warn: restricted"},
		},
		{
			name: "psa privileged", check: "pod-security", severity: Medium, gvr: Namespaces,
			bad:     ns("shop", "pod-security.kubernetes.io/enforce: privileged, pod-security.kubernetes.io/warn: baseline", "Active"),
			added:   []string{"pod-security.kubernetes.io/enforce: baseline"},
			removed: []string{"pod-security.kubernetes.io/enforce: privileged"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := obj(t, tc.bad)
			found := Scan("c", Objects{tc.gvr: {u}})
			require.Equal(t, []string{tc.check}, checksOf(found))
			assert.Equal(t, tc.severity, found[0].Severity)
			assert.True(t, Targets(tc.check, tc.gvr))
			for _, g := range tc.good {
				assert.Empty(t, Scan("c", Objects{tc.gvr: {obj(t, g)}}), g)
				_, ok := Fix(tc.check, obj(t, g))
				assert.False(t, ok, g)
			}
			before := toYAML(t, u)
			s, ok := Fix(tc.check, u)
			require.True(t, ok)
			assert.True(t, s.Editable)
			assert.Equal(t, before, toYAML(t, u))
			removed, added := diff(before, toYAML(t, s.Object))
			for _, l := range tc.added {
				assert.Contains(t, added, l)
			}
			for _, l := range tc.removed {
				assert.Contains(t, removed, l)
			}
			if tc.check != "wildcard-rbac" { // its placeholder is for the user
				assert.Empty(t, Scan("c", Objects{tc.gvr: {s.Object}}))
			}
		})
	}
}

func TestNetworkPolicyCheck(t *testing.T) {
	shop := obj(t, "apiVersion: v1\nkind: Namespace\nmetadata: {name: shop, labels: {pod-security.kubernetes.io/enforce: baseline}}")
	policy := obj(t, "apiVersion: networking.k8s.io/v1\nkind: NetworkPolicy\nmetadata: {name: p, namespace: shop}")

	found := Scan("c", Objects{Namespaces: {shop}, NetworkPolicies: {}})
	require.Equal(t, []string{"no-network-policy"}, checksOf(found))
	assert.Equal(t, "shop", found[0].Ref.Name)
	assert.Empty(t, Scan("c", Objects{Namespaces: {shop}, NetworkPolicies: {policy}}))
	assert.Empty(t, Scan("c", Objects{Namespaces: {shop}}), "unreadable policies are not a finding")

	s, ok := Fix("no-network-policy", shop)
	require.True(t, ok)
	assert.True(t, s.Created)
	assert.False(t, s.Editable)
	assert.Equal(t, "NetworkPolicy", s.Object.GetKind())
	assert.Equal(t, "shop", s.Object.GetNamespace())
	assert.Contains(t, toYAML(t, s.Object), "- Egress")
}

func TestScanOrderAndCatalogue(t *testing.T) {
	u := deployment(t, "\n      hostPID: true\n      containers:\n      - {name: app, image: app, securityContext: {privileged: true}}")
	found := Scan("c", Objects{Deployments: {u}})
	ranks := []int{}
	for _, f := range found {
		ranks = append(ranks, severityRank[f.Severity])
	}
	assert.True(t, slices.IsSorted(ranks))
	assert.Equal(t, "privileged", found[0].Check)

	ids := map[string]bool{}
	for _, c := range Checks() {
		assert.False(t, ids[c.ID], c.ID)
		ids[c.ID] = true
		assert.NotEmpty(t, c.Title, c.ID)
		assert.NotEmpty(t, c.Why, c.ID)
		assert.NotEmpty(t, c.Remedy, c.ID)
		assert.Contains(t, severityRank, c.Severity, c.ID)
	}
	assert.True(t, Targets("privileged", Pods))
	assert.False(t, Targets("privileged", ServiceAccounts))
	assert.False(t, Targets("nope", Pods))
	_, ok := Fix("nope", u)
	assert.False(t, ok)
}
