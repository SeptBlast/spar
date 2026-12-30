//go:build envtest

package envtest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/core"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

func findingIDs(p core.SecurityPosture, namespace string) []string {
	var out []string
	for _, f := range p.Findings {
		if f.Ref.Namespace == namespace || f.Ref.Name == namespace {
			out = append(out, f.ID)
		}
	}
	return out
}

func TestEnvtestSecurityPosture(t *testing.T) {
	ctx := context.Background()
	ns := createNamespace(t, "posture")
	labels := map[string]string{"app": "web"}
	yes := true
	_, err := adminKube.AppsV1().Deployments(ns).Create(ctx, &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: corev1.PodSpec{Containers: []corev1.Container{{
				Name: "c", Image: "web:latest", SecurityContext: &corev1.SecurityContext{Privileged: &yes},
				Env: []corev1.EnvVar{{Name: "P", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "db"}, Key: "password"}}}},
			}}}},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = adminKube.CoreV1().Secrets(ns).Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "db"}, StringData: map[string]string{"password": "hunter2-topsecret"},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = adminKube.CoreV1().Pods(ns).Create(ctx, podSpec("bare", nil), metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = adminKube.CoreV1().ServiceAccounts(ns).Create(ctx,
		&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "default"}}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = adminKube.RbacV1().Roles(ns).Create(ctx, &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: "all"},
		Rules:      []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"*"}, Verbs: []string{"*"}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = adminKube.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: ns + "-admin"},
		RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "cluster-admin"},
		Subjects:   []rbacv1.Subject{{APIGroup: "rbac.authorization.k8s.io", Kind: "User", Name: "jane"}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = adminKube.RbacV1().ClusterRoleBindings().Delete(context.Background(), ns+"-admin", metav1.DeleteOptions{})
	})
	covered := createNamespace(t, "covered")
	_, err = adminKube.NetworkingV1().NetworkPolicies(covered).Create(ctx,
		&networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: "p"}}, metav1.CreateOptions{})
	require.NoError(t, err)

	// Reads work on a read-only cluster.
	b := adminBackend(t, backendOpts{tags: config.ClusterTags{ReadOnly: true}})
	all, err := b.core.SecurityPosture(ctx, b.id, core.SecurityQuery{})
	require.NoError(t, err)
	assert.Empty(t, all.Skipped)
	assert.NotEmpty(t, all.Checks)
	assert.ElementsMatch(t, []string{
		"privileged/Deployment/" + ns + "/web",
		"run-as-root/Deployment/" + ns + "/web",
		"privilege-escalation/Deployment/" + ns + "/web",
		"missing-limits/Deployment/" + ns + "/web",
		"latest-tag/Deployment/" + ns + "/web",
		"missing-probes/Deployment/" + ns + "/web",
		"secret-env/Deployment/" + ns + "/web",
		"run-as-root/Pod/" + ns + "/bare",
		"privilege-escalation/Pod/" + ns + "/bare",
		"missing-limits/Pod/" + ns + "/bare",
		"latest-tag/Pod/" + ns + "/bare",
		"missing-probes/Pod/" + ns + "/bare",
		"default-sa-token/ServiceAccount/" + ns + "/default",
		"wildcard-rbac/Role/" + ns + "/all",
		"no-network-policy/Namespace//" + ns,
		"pod-security/Namespace//" + ns,
	}, findingIDs(all, ns))
	assert.NotContains(t, findingIDs(all, covered), "no-network-policy/Namespace//"+covered)
	assert.True(t, slices.ContainsFunc(all.Findings, func(f core.SecurityFinding) bool {
		return f.ID == "cluster-admin-binding/ClusterRoleBinding//"+ns+"-admin" && f.Severity == "critical"
	}))

	one, err := b.core.SecurityPosture(ctx, b.id, core.SecurityQuery{Namespace: ns, Severity: "critical"})
	require.NoError(t, err)
	require.Len(t, one.Findings, 1)
	assert.Equal(t, "privileged", one.Findings[0].Check)
	assert.Equal(t, 16, one.Summary.Total, "the summary ignores severity and check")
	assert.Equal(t, 1, one.Summary.BySeverity["critical"])
	assert.Equal(t, 2, one.Summary.ByCheck["latest-tag"])
	byCheck, err := b.core.SecurityPosture(ctx, b.id, core.SecurityQuery{Namespace: ns, Check: "wildcard-rbac"})
	require.NoError(t, err)
	require.Len(t, byCheck.Findings, 1)

	// An unedited placeholder cannot be saved.
	tagFix, err := b.core.SecurityFix(ctx, one.Findings[0].Ref, "latest-tag")
	require.NoError(t, err)
	writer := adminBackend(t, backendOpts{})
	ref := one.Findings[0].Ref
	ref.Cluster = writer.id
	_, err = writer.core.Apply(ctx, ref, tagFix.After, tagFix.ResourceVersion)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "REPLACE_WITH_VERSION")

	// A Pod's YAML is for creating it again.
	podRef := stream.ObjectRef{Cluster: b.id, GVR: podsGVR, Namespace: ns, Name: "bare"}
	podFix, err := b.core.SecurityFix(ctx, podRef, "latest-tag")
	require.NoError(t, err)
	assert.False(t, podFix.Editable)
	for _, field := range []string{"uid:", "resourceVersion:", "creationTimestamp:", "status:"} {
		assert.NotContains(t, podFix.After, field)
		assert.NotContains(t, podFix.Before, field)
	}

	fix, err := b.core.SecurityFix(ctx, one.Findings[0].Ref, "privileged")
	require.NoError(t, err)
	assert.True(t, fix.Editable)
	assert.NotEmpty(t, fix.ResourceVersion)
	assert.Contains(t, fix.Before, "privileged: true")
	assert.Contains(t, fix.After, "privileged: false")
	for _, f := range all.Findings {
		if f.Ref.Namespace != ns && f.Ref.Name != ns {
			continue
		}
		got, err := b.core.SecurityFix(ctx, f.Ref, f.Check)
		require.NoError(t, err, f.ID)
		assert.NotContains(t, got.Before+got.After+f.Title, "hunter2", f.ID)
		assert.NotContains(t, got.After, "managedFields", f.ID)
	}
}

// The suggested change is what the guarded Apply path saves.
func TestEnvtestSecurityFixApplies(t *testing.T) {
	ctx := context.Background()
	ns := createNamespace(t, "fix")
	b := adminBackend(t, backendOpts{})
	ref := stream.ObjectRef{Cluster: b.id, GVR: resources.GVR{Version: "v1", Resource: "namespaces"}, Name: ns}

	fix, err := b.core.SecurityFix(ctx, ref, "pod-security")
	require.NoError(t, err)
	_, err = b.core.Apply(ctx, ref, fix.After, fix.ResourceVersion)
	require.NoError(t, err)
	_, err = b.core.SecurityFix(ctx, ref, "pod-security")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no longer fails")

	created, err := b.core.SecurityFix(ctx, ref, "no-network-policy")
	require.NoError(t, err)
	assert.True(t, created.Created)
	assert.Empty(t, created.Before)
	assert.Contains(t, created.After, "name: default-deny")
}

func TestEnvtestSecurityNamespaceScopedUser(t *testing.T) {
	ctx := context.Background()
	ns := createNamespace(t, "scoped")
	_, err := adminKube.CoreV1().Pods(ns).Create(ctx, podSpec("a1", nil), metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = adminKube.RbacV1().Roles(ns).Create(ctx, &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: "reader"},
		Rules:      []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list", "watch"}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = adminKube.RbacV1().RoleBindings(ns).Create(ctx, &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "reader"},
		RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: "reader"},
		Subjects:   []rbacv1.Subject{{APIGroup: "rbac.authorization.k8s.io", Kind: "User", Name: "scoped-user"}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	user, err := testEnv.AddUser(envtest.User{Name: "scoped-user"}, nil)
	require.NoError(t, err)
	raw, err := user.KubeConfig()
	require.NoError(t, err)
	kc, err := clientcmd.Load(raw)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "scoped.kubeconfig")
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	b := newBackend(t, path, kc.CurrentContext, backendOpts{degradeOnForbidden: true})

	got, err := b.core.SecurityPosture(ctx, b.id, core.SecurityQuery{Namespace: ns})
	require.NoError(t, err)
	assert.NotEmpty(t, findingIDs(got, ns))
	for _, f := range got.Findings {
		assert.Equal(t, "Pod", f.Kind, f.ID)
	}
	skipped := strings.Join(got.Skipped, "\n")
	for _, r := range []string{"deployments:", "namespaces:", "networkpolicies:"} {
		assert.Contains(t, skipped, r)
	}
	assert.NotContains(t, skipped, "pods:")
	clusters, err := b.core.ListClusters(ctx)
	require.NoError(t, err)
	for _, c := range clusters {
		assert.NotEqual(t, cluster.Degraded, c.State, "skipped resources do not degrade the cluster")
	}
}

func TestEnvtestSecurityTrivyReports(t *testing.T) {
	ctx := context.Background()
	ns := createNamespace(t, "trivy")
	b := adminBackend(t, backendOpts{})
	none, err := b.core.SecurityReports(ctx, b.id, "")
	require.NoError(t, err)
	assert.Empty(t, none.Types)
	assert.Empty(t, none.Reports)

	opts := envtest.CRDInstallOptions{Paths: []string{"../testdata/trivy"}, ErrorIfPathMissing: true}
	_, err = envtest.InstallCRDs(adminCfg, opts)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, envtest.UninstallCRDs(adminCfg, opts)) })

	labels := map[string]string{"app": "web"}
	d, err := adminKube.AppsV1().Deployments(ns).Create(ctx, &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec: appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: podSpec("x", nil).Spec}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = adminKube.AppsV1().ReplicaSets(ns).Create(ctx, &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{Name: "web-1", Labels: labels,
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(d, appsv1.SchemeGroupVersion.WithKind("Deployment"))}},
		Spec: appsv1.ReplicaSetSpec{Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: podSpec("x", nil).Spec}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	dyn, err := dynamic.NewForConfig(adminCfg)
	require.NoError(t, err)
	gvr := schema.GroupVersionResource{Group: "aquasecurity.github.io", Version: "v1alpha1", Resource: "vulnerabilityreports"}
	report := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "aquasecurity.github.io/v1alpha1", "kind": "VulnerabilityReport",
		"metadata": map[string]any{"name": "replicaset-web-1", "labels": map[string]any{
			"trivy-operator.resource.kind": "ReplicaSet", "trivy-operator.resource.name": "web-1", "trivy-operator.container.name": "c"}},
		"report": map[string]any{
			"artifact":        map[string]any{"repository": "library/busybox", "tag": "1"},
			"summary":         map[string]any{"criticalCount": int64(2)},
			"vulnerabilities": []any{map[string]any{"vulnerabilityID": "CVE-1", "severity": "CRITICAL", "resource": "libc"}},
		},
	}}
	// The API server may take a moment to serve a new CRD.
	require.Eventually(t, func() bool {
		_, err := dyn.Resource(gvr).Namespace(ns).Create(ctx, report, metav1.CreateOptions{})
		return err == nil
	}, 10*time.Second, 100*time.Millisecond)

	// Discovery is refreshed by the CRD informer.
	var got core.SecurityReports
	require.Eventually(t, func() bool {
		got, err = b.core.SecurityReports(ctx, b.id, ns)
		return err == nil && len(got.Types) == 4 && len(got.Reports) == 1
	}, 20*time.Second, 200*time.Millisecond)
	r := got.Reports[0]
	assert.Equal(t, "Deployment", r.WorkloadKind)
	assert.Equal(t, "web", r.WorkloadName)
	assert.Equal(t, "library/busybox:1", r.Image)
	assert.Equal(t, 2, r.Counts.Critical)

	// With the ReplicaSet informer running, its store names the Deployment.
	_, err = b.core.SecurityPosture(ctx, b.id, core.SecurityQuery{Namespace: ns})
	require.NoError(t, err)
	cached, err := b.core.SecurityReports(ctx, b.id, ns)
	require.NoError(t, err)
	require.Len(t, cached.Reports, 1)
	assert.Equal(t, "web", cached.Reports[0].WorkloadName)

	// An exposed secret's match is masked wherever the report is shown.
	exposed := stream.ObjectRef{Cluster: b.id, Namespace: ns, Name: "leak",
		GVR: resources.GVR{Group: "aquasecurity.github.io", Version: "v1alpha1", Resource: "exposedsecretreports"}}
	_, err = dyn.Resource(exposed.GVR.ToSchema()).Namespace(ns).Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "aquasecurity.github.io/v1alpha1", "kind": "ExposedSecretReport",
		"metadata": map[string]any{"name": "leak"},
		"report":   map[string]any{"secrets": []any{map[string]any{"ruleID": "aws", "match": "AKIAIOSFODNN7EXAMPLE"}}},
	}}, metav1.CreateOptions{})
	require.NoError(t, err)
	got1, err := b.core.Get(ctx, exposed, core.GetOptions{RevealSecret: true})
	require.NoError(t, err)
	assert.NotContains(t, got1.YAML, "AKIA")
	assert.Contains(t, got1.YAML, "ruleID: aws")
	sub, err := b.core.SubscribeObject(ctx, exposed)
	require.NoError(t, err)
	ev, _, ok := b.ev.find(sub, stream.EventObject, 0)
	require.True(t, ok)
	assert.NotContains(t, fmt.Sprint(ev.Object), "AKIA")
	_, err = b.core.Apply(ctx, exposed, got1.YAML, got1.ResourceVersion)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "masked")

	detail, err := b.core.SecurityReport(ctx, r.Ref)
	require.NoError(t, err)
	require.Len(t, detail.Items, 1)
	assert.Equal(t, "CVE-1", detail.Items[0].ID)
}
