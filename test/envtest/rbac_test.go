//go:build envtest

package envtest

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/stream"
)

func TestEnvtestNamespaceScopedUser(t *testing.T) {
	ctx := context.Background()
	const ns = "team-a"
	createNamespace(t, ns)
	_, err := adminKube.CoreV1().Pods(ns).Create(ctx, podSpec("a1", nil), metav1.CreateOptions{})
	require.NoError(t, err)

	_, err = adminKube.RbacV1().Roles(ns).Create(ctx, &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: "pod-reader"},
		Rules:      []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list", "watch"}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = adminKube.RbacV1().RoleBindings(ns).Create(ctx, &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "pod-reader"},
		RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: "pod-reader"},
		Subjects:   []rbacv1.Subject{{APIGroup: "rbac.authorization.k8s.io", Kind: "User", Name: "team-a-user"}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	user, err := testEnv.AddUser(envtest.User{Name: "team-a-user"}, nil)
	require.NoError(t, err)
	raw, err := user.KubeConfig()
	require.NoError(t, err)
	kc, err := clientcmd.Load(raw)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "team-a.kubeconfig")
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	b := newBackend(t, path, kc.CurrentContext, backendOpts{})

	_, err = b.core.Subscribe(ctx, stream.Query{Clusters: []string{b.id}, GVR: podsGVR})
	require.Error(t, err)
	require.Equal(t, apierr.Forbidden, codeOf(t, err))
	require.Contains(t, err.Error(), "select a namespace")

	sub, err := b.core.Subscribe(ctx, stream.Query{Clusters: []string{b.id}, GVR: podsGVR, Namespaces: []string{ns}})
	require.NoError(t, err)
	snap, _, ok := b.ev.find(sub, stream.EventSnapshot, 0)
	require.True(t, ok)
	rows := rowsOf(t, snap.Rows)
	require.Len(t, rows, 1)
	require.Equal(t, "a1", rows[0].Name)
}
