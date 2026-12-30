//go:build envtest

package envtest

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/stretchr/testify/require"
)

// envtest has no kubelet: an admin's request through the proxy of a Ready node
// fails, a user without nodes/proxy is refused, and either way the claims are
// still totalled.
func TestEnvtestStorageSummary(t *testing.T) {
	ctx := context.Background()
	ns := createNamespace(t, "storage")
	const className, node = "spar-envtest", "storage-node"

	_, err := adminKube.StorageV1().StorageClasses().Create(ctx, &storagev1.StorageClass{
		ObjectMeta: metav1.ObjectMeta{Name: className}, Provisioner: "example.com/disk",
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = adminKube.StorageV1().StorageClasses().Delete(ctx, className, metav1.DeleteOptions{}) })
	n, err := adminKube.CoreV1().Nodes().Create(ctx, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: node}}, metav1.CreateOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = adminKube.CoreV1().Nodes().Delete(ctx, node, metav1.DeleteOptions{}) })
	// A node that is not Ready is not asked.
	n.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}
	_, err = adminKube.CoreV1().Nodes().UpdateStatus(ctx, n, metav1.UpdateOptions{})
	require.NoError(t, err)

	size := resource.MustParse("2Gi")
	name := className
	pvc, err := adminKube.CoreV1().PersistentVolumeClaims(ns).Create(ctx, &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "data"},
		Spec: corev1.PersistentVolumeClaimSpec{
			StorageClassName: &name,
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources:        corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: size}},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	pvc.Status.Phase = corev1.ClaimBound
	pvc.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: size}
	_, err = adminKube.CoreV1().PersistentVolumeClaims(ns).UpdateStatus(ctx, pvc, metav1.UpdateOptions{})
	require.NoError(t, err)

	pod := podSpec("mounts-data", nil)
	pod.Spec.NodeName = node
	pod.Spec.Volumes = []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{
		PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data"},
	}}}
	_, err = adminKube.CoreV1().Pods(ns).Create(ctx, pod, metav1.CreateOptions{})
	require.NoError(t, err)

	pool := resource.MustParse("100Gi")
	_, err = adminKube.StorageV1().CSIStorageCapacities(ns).Create(ctx, &storagev1.CSIStorageCapacity{
		ObjectMeta: metav1.ObjectMeta{Name: "pool"}, StorageClassName: className, Capacity: &pool,
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	var proxied atomic.Int64
	admin := adminBackend(t, backendOpts{wrap: func(rt http.RoundTripper) http.RoundTripper {
		return roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/api/v1/nodes/"+node+"/proxy/stats/summary" {
				proxied.Add(1)
			}
			return rt.RoundTrip(r)
		})
	}})
	s, err := admin.core.StorageSummary(ctx, admin.id, []string{ns})
	require.NoError(t, err)
	found := false
	for _, c := range s.Classes {
		if c.Name != className {
			continue
		}
		found = true
		require.Equal(t, "example.com/disk", c.Provisioner)
		require.Equal(t, 1, c.Bound)
		require.Equal(t, size.Value(), c.CapacityBytes)
		require.True(t, c.PoolReported)
		require.Equal(t, pool.Value(), c.PoolBytes)
	}
	require.True(t, found, "class %s in %+v", className, s.Classes)
	require.Contains(t, s.UsageError, "1 of 1 nodes did not report volume usage")
	require.Positive(t, proxied.Load(), "the node proxy was asked")

	// A user who may read the namespace's claims and pods, but no nodes/proxy.
	const user = "storage-reader"
	_, err = adminKube.RbacV1().Roles(ns).Create(ctx, &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: user},
		Rules: []rbacv1.PolicyRule{{
			APIGroups: []string{""}, Resources: []string{"pods", "persistentvolumeclaims"}, Verbs: []string{"get", "list", "watch"},
		}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = adminKube.RbacV1().RoleBindings(ns).Create(ctx, &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: user},
		RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: user},
		Subjects:   []rbacv1.Subject{{APIGroup: "rbac.authorization.k8s.io", Kind: "User", Name: user}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	added, err := testEnv.AddUser(envtest.User{Name: user}, nil)
	require.NoError(t, err)
	raw, err := added.KubeConfig()
	require.NoError(t, err)
	kc, err := clientcmd.Load(raw)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "reader.kubeconfig")
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	reader := newBackend(t, path, kc.CurrentContext, backendOpts{})

	s, err = reader.core.StorageSummary(ctx, reader.id, []string{ns})
	require.NoError(t, err)
	require.Len(t, s.Classes, 1)
	require.Equal(t, "(unknown)", s.Classes[0].Provisioner)
	require.Equal(t, "Volume usage needs permission to get nodes/proxy", s.UsageError)
	require.Len(t, s.Notices, 2, "StorageClasses and CSIStorageCapacity refused")
}
