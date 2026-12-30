package security

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Only the control plane's own identities may hold cluster-admin unremarked.
func TestClusterAdminSystemSubjects(t *testing.T) {
	binding := func(subject string) Objects {
		return Objects{ClusterRoleBindings: {obj(t, `
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: b}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: cluster-admin}
subjects: [`+subject+`]`)}}
	}
	for _, subject := range []string{
		`{kind: User, name: "system:anonymous"}`,
		`{kind: Group, name: "system:unauthenticated"}`,
		`{kind: Group, name: "system:authenticated"}`,
		`{kind: Group, name: "system:serviceaccounts"}`,
		`{kind: Group, name: "system:serviceaccounts:shop"}`,
		`{kind: User, name: "system:serviceaccount:shop:default"}`,
		`{kind: User, name: "system:kube-made-up"}`,
		`{kind: Group, name: "system:nodes"}`,
		`{kind: User, name: "system:kube-proxy"}`,
		`{kind: User, name: "system:kube-aggregator"}`,
		`{kind: User, name: "system:addon-manager"}`,
		`{kind: Group, name: "system:serviceaccounts:kube-system"}`,
		// A user of a group's name is not the group.
		`{kind: User, name: "system:masters"}`,
	} {
		found := Scan("c", binding(subject))
		require.Len(t, found, 1, subject)
		s, ok := Fix("cluster-admin-binding", binding(subject)[ClusterRoleBindings][0])
		require.True(t, ok, subject)
		assert.Empty(t, s.Object.Object["subjects"], "the fix removes %s", subject)
	}
	for _, subject := range []string{
		`{kind: Group, name: "system:masters"}`,
		`{kind: User, name: "system:kube-controller-manager"}`,
		`{kind: User, name: "system:kube-scheduler"}`,
		`{kind: User, name: "system:apiserver"}`,
		`{kind: ServiceAccount, name: x, namespace: kube-system}`,
		`{kind: User, name: "system:serviceaccount:kube-system:x"}`,
	} {
		assert.Empty(t, Scan("c", binding(subject)), subject)
	}
}

func containerYAML(extra string) string {
	return "\n      containers:" + goodContainer + extra
}

func findings(t *testing.T, spec string) []string {
	t.Helper()
	return checksOf(Scan("c", Objects{Deployments: {deployment(t, spec)}}))
}

func fixed(t *testing.T, check, spec string) string {
	t.Helper()
	s, ok := Fix(check, deployment(t, spec))
	require.True(t, ok, check)
	return toYAML(t, s.Object)
}

func TestProbeFixUsesATCPPortOrAPlaceholder(t *testing.T) {
	without := strings.Replace(goodContainer, "\n        livenessProbe: {tcpSocket: {port: 80}}", "", 1)
	for ports, want := range map[string]string{
		"": "port: REPLACE_WITH_PORT",
		"\n        ports: [{containerPort: 53, protocol: UDP}]":                                       "port: REPLACE_WITH_PORT",
		"\n        ports: [{containerPort: 53, protocol: UDP}, {containerPort: 5353, protocol: TCP}]": "port: 5353",
	} {
		assert.Contains(t, fixed(t, "missing-probes", "\n      containers:"+without+ports), want, ports)
	}
}

func TestWildcardRBACVariants(t *testing.T) {
	role := func(rule string) Objects {
		return Objects{ClusterRoles: {obj(t, "apiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata: {name: ops}\nrules:\n- "+rule)}}
	}
	for rule, want := range map[string][]string{
		`{apiGroups: ["*"], resources: [deployments], verbs: [get]}`:      {"REPLACE_WITH_API_GROUP", "- deployments"},
		`{apiGroups: [apps], resources: [pods, "*/scale"], verbs: [get]}`: {"- pods", "REPLACE_WITH_RESOURCES"},
		`{nonResourceURLs: ["*"], verbs: [get]}`:                          {"REPLACE_WITH_URL"},
	} {
		require.Equal(t, []string{"wildcard-rbac"}, checksOf(Scan("c", role(rule))), rule)
		s, ok := Fix("wildcard-rbac", role(rule)[ClusterRoles][0])
		require.True(t, ok)
		got := toYAML(t, s.Object)
		for _, w := range want {
			assert.Contains(t, got, w, rule)
		}
		assert.NotContains(t, got, "*", rule)
	}
	// A path prefix is not everything.
	assert.Empty(t, Scan("c", role(`{nonResourceURLs: ["/healthz/*"], verbs: [get]}`)))
	i := slices.IndexFunc(Checks(), func(c CheckInfo) bool { return c.ID == "wildcard-rbac" })
	assert.Contains(t, Checks()[i].Remedy, "API groups")
}

func TestPodLevelLimitsCount(t *testing.T) {
	bare := strings.Replace(goodContainer, "resources: {limits: {cpu: 100m, memory: 64Mi}}", "resources: {}", 1)
	assert.Empty(t, findings(t, "\n      resources: {limits: {cpu: 100m, memory: 64Mi}}\n      containers:"+bare))
	got := fixed(t, "missing-limits", "\n      resources: {limits: {cpu: 100m}}\n      containers:"+bare)
	assert.Contains(t, got, "memory: 256Mi")
	assert.NotContains(t, got, "cpu: 500m")
	// A missing CPU limit alone is a finding.
	assert.Equal(t, []string{"missing-limits"}, findings(t,
		"\n      containers:"+strings.Replace(goodContainer, "cpu: 100m, ", "", 1)))
}

func TestSecretEnvFixVolumes(t *testing.T) {
	long := strings.Repeat("a", 70)
	var env []string
	for i, name := range []string{"a.b", "a-b", long + "x", long + "y"} {
		env = append(env, fmt.Sprintf("\n        - {name: V%d, valueFrom: {secretKeyRef: {name: %s, key: k}}}", i, name))
	}
	u := deployment(t, containerYAML("\n        env:"+strings.Join(env, ""))+`
        envFrom: [{secretRef: {name: opt, optional: true}}]
      volumes: [{name: secret-a-b, emptyDir: {}}]`)
	s, ok := Fix("secret-env", u)
	require.True(t, ok)
	p, ok := typedSpec(specMap(s.Object, "Deployment"), "Deployment")
	require.True(t, ok)
	secrets := map[string]string{} // volume -> Secret
	for _, v := range p.Volumes {
		require.LessOrEqual(t, len(v.Name), 63, v.Name)
		_, dup := secrets[v.Name]
		require.False(t, dup, "duplicate volume %s", v.Name)
		secrets[v.Name] = ""
		if v.Secret != nil {
			secrets[v.Name] = v.Secret.SecretName
			assert.Equal(t, v.Secret.SecretName == "opt", v.Secret.Optional != nil && *v.Secret.Optional, v.Secret.SecretName)
		}
	}
	mounts := p.Containers[0].VolumeMounts
	require.Len(t, mounts, 5)
	for _, m := range mounts {
		assert.Equal(t, secretMountDir+secrets[m.Name], m.MountPath, "each path mounts its own Secret")
	}
}

func TestEphemeralContainersAreChecked(t *testing.T) {
	const debug = `
  ephemeralContainers: [{name: dbg, image: "x:1", securityContext: {privileged: true}}]`
	bare := obj(t, "apiVersion: v1\nkind: Pod\nmetadata: {name: p, namespace: ns, uid: p}\nspec:\n  containers: []"+debug)
	found := Scan("c", Objects{Pods: {bare}})
	require.Contains(t, checksOf(found), "privileged")
	s, ok := Fix("privileged", bare)
	require.True(t, ok)
	assert.Contains(t, toYAML(t, s.Object), "privileged: false")

	// A pod covered by its template still has its debug containers read.
	covered := obj(t, `
apiVersion: v1
kind: Pod
metadata: {name: web-0, namespace: shop, uid: p2, ownerReferences: [{apiVersion: apps/v1, kind: StatefulSet, name: db, uid: s, controller: true}]}
spec:
  containers: [{name: app, image: app}]`+debug)
	set := owned(t, "StatefulSet", "db", "s", "", "", "")
	found = Scan("c", Objects{StatefulSets: {set}, Pods: {covered}})
	var onPod []string
	for _, f := range found {
		if f.Ref.Name == "web-0" {
			onPod = append(onPod, f.Check)
			assert.Contains(t, f.Title, "dbg")
		}
	}
	assert.ElementsMatch(t, []string{"privileged", "privilege-escalation", "run-as-root"}, onPod)
}

func TestRootAndWindowsEdges(t *testing.T) {
	noNonRoot := strings.Replace(goodContainer, "runAsNonRoot: true, ", "", 1)
	assert.Empty(t, findings(t, "\n      securityContext: {runAsNonRoot: true}\n      containers:"+noNonRoot))
	override := strings.Replace(goodContainer, "runAsNonRoot: true", "runAsNonRoot: false", 1)
	assert.Equal(t, []string{"run-as-root"}, findings(t, "\n      securityContext: {runAsNonRoot: true}\n      containers:"+override))
	windows := strings.Replace(goodContainer, "securityContext: {runAsNonRoot: true, allowPrivilegeEscalation: false}", "securityContext: {}", 1)
	assert.Empty(t, findings(t, "\n      nodeSelector: {kubernetes.io/os: windows}\n      containers:"+windows))

	i := slices.IndexFunc(Checks(), func(c CheckInfo) bool { return c.ID == "privilege-escalation" })
	assert.Contains(t, Checks()[i].Remedy, "privileged off")
}

func TestFinishedAndDeletedAreSkipped(t *testing.T) {
	for _, phase := range []string{"Failed", "Succeeded"} {
		pod := obj(t, "apiVersion: v1\nkind: Pod\nmetadata: {name: p, namespace: ns}\nspec: {containers: [{name: a, image: a}]}\nstatus: {phase: "+phase+"}")
		assert.Empty(t, Scan("c", Objects{Pods: {pod}}), phase)
	}
	ns := obj(t, "apiVersion: v1\nkind: Namespace\nmetadata: {name: gone, deletionTimestamp: \"2026-01-01T00:00:00Z\"}")
	assert.Empty(t, Scan("c", Objects{Namespaces: {ns}, NetworkPolicies: {}}))
}

// A provider's own binding is exempt only as that exact pair.
func TestProviderAdminBindings(t *testing.T) {
	scan := func(kind, name, namespace, subject string) []Finding {
		gvr := ClusterRoleBindings
		if namespace != "" {
			gvr = RoleBindings
		}
		return Scan("c", Objects{gvr: {obj(t, fmt.Sprintf(`
apiVersion: rbac.authorization.k8s.io/v1
kind: %s
metadata: {name: %q, namespace: %q}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: cluster-admin}
subjects: [%s]`, kind, name, namespace, subject))}})
	}
	const (
		eks     = `{kind: User, name: "eks:addon-manager"}`
		kubeadm = `{kind: Group, name: "kubeadm:cluster-admins"}`
	)
	assert.Empty(t, scan("ClusterRoleBinding", "eks:addon-cluster-admin", "", eks))
	assert.Empty(t, scan("ClusterRoleBinding", "kubeadm:cluster-admins", "", kubeadm))
	for name, subject := range map[string]string{
		"mine":                    eks,
		"eks:addon-cluster-admin": `{kind: User, name: "eks:someone-else"}`,
		"eks:other":               eks,
		"kubeadm:cluster-admins":  eks,
	} {
		assert.Len(t, scan("ClusterRoleBinding", name, "", subject), 1, name+" "+subject)
	}
	assert.Len(t, scan("RoleBinding", "eks:addon-cluster-admin", "ns", eks), 1)

	aks := scan("ClusterRoleBinding", "aks-cluster-admin-binding", "", `{kind: User, name: clusterAdmin}, {kind: User, name: clusterUser}`)
	require.Len(t, aks, 1)
	assert.Contains(t, aks[0].Title, "made by AKS")

	// The fix keeps the provider's subject and removes the others.
	both := obj(t, `
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: "eks:addon-cluster-admin"}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: cluster-admin}
subjects: [{kind: User, name: "eks:addon-manager"}, {kind: User, name: jane}]`)
	s, ok := Fix("cluster-admin-binding", both)
	require.True(t, ok)
	got := toYAML(t, s.Object)
	assert.Contains(t, got, "eks:addon-manager")
	assert.NotContains(t, got, "jane")
}
