//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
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

	"github.com/SeptBlast/spar/internal/config"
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

// fakeDCGM serves, as dcgm-exporter would, two GPUs of node: GPU 0 under the
// names before 4.9.0, used by pod and with an XID error, and GPU 1 under the
// new names, idle.
func (e *env) fakeDCGM(t *testing.T, node, pod string) {
	t.Helper()
	ctx := context.Background()
	// The idle GPU carries only the exporter's own pod labels.
	const exporter = `namespace="spar-e2e-prometheus",pod="fake-dcgm",container="exporter"`
	used := fmt.Sprintf(`gpu="0",UUID="GPU-e2e-0",modelName="NVIDIA H100",Hostname=%q,%s,`+
		`exported_namespace=%q,exported_pod=%q,exported_container="c"`, node, exporter, e.ns, pod)
	idle := fmt.Sprintf(`gpu="1",UUID="GPU-e2e-1",modelName="NVIDIA H100",hostname=%q,%s`, node, exporter)
	var file strings.Builder
	for _, s := range []struct {
		name, labels string
		value        float64
	}{
		{"DCGM_FI_DEV_GPU_UTIL", used, 75},
		{"DCGM_FI_DEV_FB_USED", used, 1024},
		{"DCGM_FI_DEV_FB_FREE", used, 3072},
		{"DCGM_FI_DEV_GPU_TEMP", used, 61},
		{"DCGM_FI_DEV_POWER_USAGE", used, 300},
		{"DCGM_FI_DEV_XID_ERRORS", used + `,err_code="79"`, 79},
		{"DCGM_FI_DEV_GPU_UTIL_RATIO", idle, 0.25},
		{"DCGM_FI_DEV_FB_USED_BYTES", idle, 2048 << 20},
		{"DCGM_FI_DEV_FB_FREE_BYTES", idle, 1024 << 20},
		{"DCGM_FI_DEV_GPU_TEMP_CELSIUS", idle, 40},
		{"DCGM_FI_DEV_BOARD_POWER_WATTS", idle, 80},
		{"DCGM_FI_DEV_XID_ERROR", idle + `,err_code="0"`, 0},
	} {
		fmt.Fprintf(&file, "%s{%s} %g\n", s.name, s.labels, s.value)
	}
	meta := metav1.ObjectMeta{Name: "fake-dcgm", Labels: map[string]string{"app": "fake-dcgm"}}
	cms := e.kube.CoreV1().ConfigMaps(prometheusNamespace)
	_, err := cms.Create(ctx, &corev1.ConfigMap{ObjectMeta: meta, Data: map[string]string{"metrics": file.String()}}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = e.kube.CoreV1().Pods(prometheusNamespace).Create(ctx, &corev1.Pod{ObjectMeta: meta, Spec: corev1.PodSpec{
		Containers: []corev1.Container{{
			Name: "exporter", Image: busybox, Command: []string{"httpd", "-f", "-p", "9400", "-h", "/www"},
			VolumeMounts: []corev1.VolumeMount{{Name: "metrics", MountPath: "/www"}},
		}},
		Volumes: []corev1.Volume{{Name: "metrics", VolumeSource: corev1.VolumeSource{
			ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: meta.Name}},
		}}},
	}}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = e.kube.CoreV1().Services(prometheusNamespace).Create(ctx, &corev1.Service{ObjectMeta: meta, Spec: corev1.ServiceSpec{
		Selector: meta.Labels, Ports: []corev1.ServicePort{{Port: 9400}},
	}}, metav1.CreateOptions{})
	require.NoError(t, err)
}

// checkGPUs reads the fake exporter's GPUs back through Prometheus.
func (e *env) checkGPUs(t *testing.T, node, pod string) {
	t.Helper()
	ctx := context.Background()
	// The 24h XID count is evaluated at whole minutes.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		got, err := e.core.GPUMetrics(ctx, e.id, node)
		if !assert.NoError(c, err) || !assert.Len(c, got.GPUs, 2, "%+v", got) {
			return
		}
		assert.True(c, got.PodMapping)
		value := func(v float64) *float64 { return &v }
		assert.Equal(c, core.GPUStat{
			Node: node, Index: "0", UUID: "GPU-e2e-0", Model: "NVIDIA H100", Namespace: e.ns, Pod: pod,
			Util: value(75), FBUsedMiB: value(1024), FBFreeMiB: value(3072), TempC: value(61), PowerW: value(300),
			LastXID: value(79), XIDs24h: value(1),
		}, got.GPUs[0])
		assert.Equal(c, core.GPUStat{
			Node: node, Index: "1", UUID: "GPU-e2e-1", Model: "NVIDIA H100",
			Util: value(25), FBUsedMiB: value(2048), FBFreeMiB: value(1024), TempC: value(40), PowerW: value(80),
			LastXID: value(0), XIDs24h: value(0),
		}, got.GPUs[1])
	}, 3*time.Minute, 5*time.Second)

	// The exporter's values never change, so every point is one of them.
	for _, tc := range []struct {
		q    core.MetricsQuery
		want []float64 // one series each, in GPU order
	}{
		{core.MetricsQuery{Target: "pod", Namespace: e.ns, Name: pod}, []float64{75}},
		{core.MetricsQuery{Target: "node", Name: node}, []float64{75, 25}},
	} {
		q := tc.q
		q.Cluster, q.Panel, q.Range = e.id, "gpu-util", "1h"
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			got, err := e.core.QueryMetrics(ctx, q)
			if !assert.NoError(c, err) {
				return
			}
			assert.Equal(c, "percent", got.Unit)
			slices.SortFunc(got.Series, func(a, b metrics.Series) int { return strings.Compare(a.Labels["gpu"], b.Labels["gpu"]) })
			var drawn []float64
			for _, s := range got.Series {
				var values []float64
				for _, p := range s.Points {
					if p.V != nil {
						values = append(values, *p.V)
					}
				}
				drawn = append(drawn, slices.Compact(values)...)
			}
			assert.Equal(c, tc.want, drawn, "%s: %+v", q.Target, got)
		}, time.Minute, 5*time.Second)
	}

	nodes, err := e.kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	require.Greater(t, len(nodes.Items), 1, "test/e2e/kind.yaml has two nodes")
	for _, other := range nodes.Items {
		if other.Name == node {
			continue
		}
		got, err := e.core.GPUMetrics(ctx, e.id, other.Name)
		require.NoError(t, err)
		assert.Empty(t, got.GPUs, other.Name)
		chart, err := e.core.QueryMetrics(ctx, core.MetricsQuery{Cluster: e.id, Target: "node", Name: other.Name, Panel: "gpu-util", Range: "1h"})
		require.NoError(t, err)
		assert.Empty(t, chart.Series, other.Name)
	}
}

// TestE2EMetricsCharts detects a real Prometheus and charts a busy pod and its
// node through the API server's service proxy, then reads a fake DCGM
// exporter's GPUs.
func TestE2EMetricsCharts(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.installPrometheus(t)
	e.runPod(t, "busy", "while :; do :; done")
	pod, err := e.kube.CoreV1().Pods(e.ns).Get(ctx, "busy", metav1.GetOptions{})
	require.NoError(t, err)

	e.runPod(t, "gpu-user", "sleep 3600")
	gpuUser, err := e.kube.CoreV1().Pods(e.ns).Get(ctx, "gpu-user", metav1.GetOptions{})
	require.NoError(t, err)
	e.fakeDCGM(t, gpuUser.Spec.NodeName, gpuUser.Name)
	// An absent exporter is remembered by MetricsSource; a Test remembers
	// nothing, so wait with it until the exporter is scraped.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		st, err := e.core.TestMetricsSource(ctx, e.id, config.MetricsSource{}, "")
		if assert.NoError(c, err) {
			assert.True(c, st.DCGM, st.Problem)
		}
	}, 3*time.Minute, 5*time.Second)

	st, err := e.core.MetricsSource(ctx, e.id)
	require.NoError(t, err)
	require.True(t, st.DCGM)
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
	e.checkGPUs(t, gpuUser.Spec.NodeName, gpuUser.Name)
}
