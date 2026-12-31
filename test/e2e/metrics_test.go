//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/kubernetes/scheme"

	"github.com/SeptBlast/spar/internal/core"
	"github.com/SeptBlast/spar/internal/metrics"
)

//go:embed prometheus.yaml
var prometheusManifest []byte

const prometheusNamespace = "spar-e2e-prometheus"

// installPrometheus applies prometheus.yaml, waits for it to be available and
// removes it after the test.
func (e *env) installPrometheus(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	docs := yaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(prometheusManifest)))
	for {
		doc, err := docs.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		obj, _, err := scheme.Codecs.UniversalDeserializer().Decode(doc, nil, nil)
		require.NoError(t, err)
		switch o := obj.(type) {
		case *corev1.Namespace:
			_, err = e.kube.CoreV1().Namespaces().Create(ctx, o, metav1.CreateOptions{})
			t.Cleanup(func() { _ = e.kube.CoreV1().Namespaces().Delete(context.Background(), o.Name, metav1.DeleteOptions{}) })
		case *corev1.ServiceAccount:
			_, err = e.kube.CoreV1().ServiceAccounts(o.Namespace).Create(ctx, o, metav1.CreateOptions{})
		case *rbacv1.ClusterRole:
			_, err = e.kube.RbacV1().ClusterRoles().Create(ctx, o, metav1.CreateOptions{})
			t.Cleanup(func() {
				_ = e.kube.RbacV1().ClusterRoles().Delete(context.Background(), o.Name, metav1.DeleteOptions{})
			})
		case *rbacv1.ClusterRoleBinding:
			_, err = e.kube.RbacV1().ClusterRoleBindings().Create(ctx, o, metav1.CreateOptions{})
			t.Cleanup(func() {
				_ = e.kube.RbacV1().ClusterRoleBindings().Delete(context.Background(), o.Name, metav1.DeleteOptions{})
			})
		case *corev1.ConfigMap:
			_, err = e.kube.CoreV1().ConfigMaps(o.Namespace).Create(ctx, o, metav1.CreateOptions{})
		case *appsv1.Deployment:
			_, err = e.kube.AppsV1().Deployments(o.Namespace).Create(ctx, o, metav1.CreateOptions{})
		case *corev1.Service:
			_, err = e.kube.CoreV1().Services(o.Namespace).Create(ctx, o, metav1.CreateOptions{})
		default:
			t.Fatalf("prometheus.yaml: unexpected %T", obj)
		}
		// Left by an interrupted run of this test.
		if !apierrors.IsAlreadyExists(err) {
			require.NoError(t, err)
		}
	}
	require.Eventually(t, func() bool {
		d, err := e.kube.AppsV1().Deployments(prometheusNamespace).Get(ctx, "prometheus", metav1.GetOptions{})
		return err == nil && d.Status.AvailableReplicas == 1
	}, 3*time.Minute, time.Second, "Prometheus did not start (image pull?)")
}

// TestE2EMetricsCharts detects a real Prometheus and charts a busy pod and its
// node through the API server's service proxy.
func TestE2EMetricsCharts(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.installPrometheus(t)
	e.runPod(t, "busy", "while :; do :; done")
	pod, err := e.kube.CoreV1().Pods(e.ns).Get(ctx, "busy", metav1.GetOptions{})
	require.NoError(t, err)

	st, err := e.core.MetricsSource(ctx, e.id)
	require.NoError(t, err)
	require.Equal(t, "detected", st.Origin)
	require.Equal(t, prometheusNamespace+"/prometheus:web", st.Endpoint, st.Problem)

	for _, q := range []core.MetricsQuery{
		{Target: "pod", Namespace: e.ns, Name: "busy"},
		{Target: "node", Name: pod.Spec.NodeName},
	} {
		q.Cluster, q.Panel, q.Range = e.id, "cpu", "1h"
		// A rate needs two scrapes. A failure prints the last answer.
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			got, err := e.core.QueryMetrics(ctx, q)
			if !assert.NoError(c, err) {
				return
			}
			assert.Equal(c, "cores", got.Unit)
			assert.True(c, slices.ContainsFunc(got.Series, func(s metrics.Series) bool {
				return slices.ContainsFunc(s.Points, func(p metrics.Point) bool { return p.V != nil && *p.V > 0 })
			}), "no %s CPU point: %+v", q.Target, got)
			if q.Target == "node" {
				assert.Equal(c, "containers", got.Basis)
			}
		}, 3*time.Minute, 5*time.Second)
	}
}
