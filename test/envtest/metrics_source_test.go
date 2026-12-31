//go:build envtest

package envtest

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Detection against real Services, and the real API server's answers on the
// service proxy. No Prometheus runs, so the probe reports why.
func TestEnvtestMetricsSource(t *testing.T) {
	ctx := context.Background()
	ns := createNamespace(t, "monitoring")
	svc, err := adminKube.CoreV1().Services(ns).Create(ctx, &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "prometheus-operated", Labels: map[string]string{"operated-prometheus": "true"}},
		Spec:       corev1.ServiceSpec{ClusterIP: corev1.ClusterIPNone, Ports: []corev1.ServicePort{{Name: "web", Port: 9090}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = adminKube.CoreV1().Services(ns).Delete(ctx, svc.Name, metav1.DeleteOptions{}) })

	admin := adminBackend(t, backendOpts{})
	st, err := admin.core.MetricsSource(ctx, admin.id)
	require.NoError(t, err)
	assert.Equal(t, "service", st.Mode)
	assert.Equal(t, "detected", st.Origin)
	assert.Equal(t, ns+"/prometheus-operated:web", st.Endpoint)
	assert.Equal(t, "Prometheus is unavailable (HTTP 503)", st.Problem)

	// A user limited to the namespace is detected for there, and without
	// services/proxy is told the API server refused.
	_, err = adminKube.RbacV1().Roles(ns).Create(ctx, &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: "service-reader"},
		Rules:      []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"services"}, Verbs: []string{"get", "list"}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = adminKube.RbacV1().RoleBindings(ns).Create(ctx, &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "service-reader"},
		RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: "service-reader"},
		Subjects:   []rbacv1.Subject{{APIGroup: "rbac.authorization.k8s.io", Kind: "User", Name: "metrics-user"}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	user, err := testEnv.AddUser(envtest.User{Name: "metrics-user"}, nil)
	require.NoError(t, err)
	raw, err := user.KubeConfig()
	require.NoError(t, err)
	kc, err := clientcmd.Load(raw)
	require.NoError(t, err)
	kc.Contexts[kc.CurrentContext].Namespace = ns
	path := filepath.Join(t.TempDir(), "metrics-user.kubeconfig")
	require.NoError(t, clientcmd.WriteToFile(*kc, path))
	require.NoError(t, os.Chmod(path, 0o600))
	limited := newBackend(t, path, kc.CurrentContext, backendOpts{})

	st, err = limited.core.MetricsSource(ctx, limited.id)
	require.NoError(t, err)
	assert.Equal(t, ns+"/prometheus-operated:web", st.Endpoint)
	assert.Contains(t, st.Problem, "The API server refused the service proxy")
	assert.Contains(t, st.Problem, "services/proxy")
}
