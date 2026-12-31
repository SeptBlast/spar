package core

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/stream"
)

func podMetrics(ns, name string, containers ...[2]string) *unstructured.Unstructured {
	cs := make([]any, 0, len(containers))
	for i, c := range containers {
		cs = append(cs, map[string]any{"name": "c" + string(rune('0'+i)), "usage": map[string]any{"cpu": c[0], "memory": c[1]}})
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "metrics.k8s.io/v1beta1", "kind": "PodMetrics",
		"metadata":  map[string]any{"name": name, "namespace": ns},
		"timestamp": "2026-10-20T00:00:00Z", "window": "15s",
		"containers": cs,
	}}
}

func withMetricsAPI(fc *fakeCluster) {
	fc.disc.add(&metav1.APIResourceList{GroupVersion: "metrics.k8s.io/v1beta1", APIResources: []metav1.APIResource{
		{Name: "pods", Kind: "PodMetrics", Namespaced: true, Verbs: []string{"get", "list"}},
		{Name: "nodes", Kind: "NodeMetrics", Verbs: []string{"get", "list"}},
	}})
}

func TestPodMetricsSumsContainers(t *testing.T) {
	f := newFixture(t)
	fc := f.clusters["dev"]
	withMetricsAPI(fc)
	for _, o := range []*unstructured.Unstructured{
		podMetrics("a", "web", [2]string{"200m", "100Mi"}, [2]string{"50m", "28Mi"}),
		podMetrics("a", "big", [2]string{"1500m", "1Gi"}, [2]string{"1", "1Gi"}),
		podMetrics("b", "tiny", [2]string{"1234567n", "123456Ki"}),
	} {
		require.NoError(t, fc.dyn.Tracker().Create(podMetricsGVR, o, o.GetNamespace()))
	}
	ctx := context.Background()

	all, err := f.core.PodMetrics(ctx, "dev", nil)
	require.NoError(t, err)
	require.Equal(t, map[string]Usage{
		"a/web":  {CPU: "250m", Memory: "128Mi"},
		"a/big":  {CPU: "2500m", Memory: "2Gi"},
		"b/tiny": {CPU: "2m", Memory: "121Mi"},
	}, all)

	onlyA, err := f.core.PodMetrics(ctx, "dev", []string{"a"})
	require.NoError(t, err)
	require.Len(t, onlyA, 2)
	require.Contains(t, onlyA, "a/web")

	two, err := f.core.PodMetrics(ctx, "dev", []string{"a", "b"})
	require.NoError(t, err)
	require.Len(t, two, 3)
}

func TestPodMetricsMissingAPIIsNotFound(t *testing.T) {
	f := newFixture(t)
	_, err := f.core.PodMetrics(context.Background(), "dev", nil)
	require.Equal(t, apierr.NotFound, codeOf(t, err))
	require.Equal(t, "metrics-server is not installed", msgOf(t, err))
}

// PodMetrics never dials: a cluster that is not connected is unreachable.
func TestPodMetricsNeverDials(t *testing.T) {
	f := newFixtureWith(t, false)
	_, err := f.core.PodMetrics(context.Background(), "dev", nil)
	require.Equal(t, apierr.Unreachable, codeOf(t, err))
	require.Zero(t, f.dials.Load())
}

// Discovery of metrics.k8s.io runs once per connection, not on every poll.
func TestPodMetricsCachesDiscoveryPerConnection(t *testing.T) {
	f := newFixture(t)
	fc := f.clusters["dev"]
	withMetricsAPI(fc)
	ctx := context.Background()
	for range 3 {
		_, err := f.core.PodMetrics(ctx, "dev", nil)
		require.NoError(t, err)
	}
	require.EqualValues(t, 1, fc.disc.gvCalls.Load())
}

// A 503 from the aggregated API means metrics-server is down, not missing.
func TestPodMetrics503IsUnavailable(t *testing.T) {
	f := newFixture(t)
	fc := f.clusters["dev"]
	withMetricsAPI(fc)
	fc.dyn.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewServiceUnavailable("the server is currently unable to handle the request")
	})
	_, err := f.core.PodMetrics(context.Background(), "dev", nil)
	require.Equal(t, apierr.Unreachable, codeOf(t, err))
	require.Equal(t, "metrics-server is unavailable", msgOf(t, err))

	// Discovery itself failing with 503 (APIService unavailable) is the same.
	g := newFixture(t)
	g.clusters["dev"].disc.gvErr = apierrors.NewServiceUnavailable("unavailable")
	_, err = g.core.PodMetrics(context.Background(), "dev", nil)
	require.Equal(t, apierr.Unreachable, codeOf(t, err))
	require.Equal(t, "metrics-server is unavailable", msgOf(t, err))
}

func nodeMetrics(name, cpu, memory string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "metrics.k8s.io/v1beta1", "kind": "NodeMetrics",
		"metadata":  map[string]any{"name": name},
		"timestamp": "2026-10-20T00:00:00Z", "window": "15s",
		"usage": map[string]any{"cpu": cpu, "memory": memory},
	}}
}

func TestNodeMetrics_SumsAndKeysByNode(t *testing.T) {
	f := newFixture(t)
	fc := f.clusters["dev"]
	withMetricsAPI(fc)
	for _, o := range []*unstructured.Unstructured{nodeMetrics("n1", "1500m", "3Gi"), nodeMetrics("n2", "1234567n", "123456Ki")} {
		require.NoError(t, fc.dyn.Tracker().Create(nodeMetricsGVR, o, ""))
	}
	got, err := f.core.NodeMetrics(context.Background(), "dev")
	require.NoError(t, err)
	require.Equal(t, map[string]Usage{
		"n1": {CPU: "1500m", Memory: "3Gi"},
		"n2": {CPU: "2m", Memory: "121Mi"},
	}, got)
}

func TestNodeMetrics_NotServed(t *testing.T) {
	f := newFixture(t)
	_, err := f.core.NodeMetrics(context.Background(), "dev")
	require.Equal(t, apierr.NotFound, codeOf(t, err))
	require.Equal(t, "metrics-server is not installed", msgOf(t, err))
}

// Discovery is cached per resource: pods being served says nothing about nodes.
func TestNodeMetrics_DiscoveryPerResource(t *testing.T) {
	f := newFixture(t)
	f.clusters["dev"].disc.add(&metav1.APIResourceList{GroupVersion: "metrics.k8s.io/v1beta1", APIResources: []metav1.APIResource{
		{Name: "pods", Kind: "PodMetrics", Namespaced: true, Verbs: []string{"get", "list"}},
	}})
	ctx := context.Background()
	_, err := f.core.PodMetrics(ctx, "dev", nil)
	require.NoError(t, err)
	_, err = f.core.NodeMetrics(ctx, "dev")
	require.Equal(t, apierr.NotFound, codeOf(t, err))
}

func TestNodeMetrics_503(t *testing.T) {
	f := newFixture(t)
	fc := f.clusters["dev"]
	withMetricsAPI(fc)
	fc.dyn.PrependReactor("list", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewServiceUnavailable("down")
	})
	_, err := f.core.NodeMetrics(context.Background(), "dev")
	require.Equal(t, apierr.Unreachable, codeOf(t, err))
	require.Equal(t, "metrics-server is unavailable", msgOf(t, err))
}

func TestContainerMetrics_PerContainer(t *testing.T) {
	f := newFixture(t)
	fc := f.clusters["dev"]
	withMetricsAPI(fc)
	web := podMetrics("a", "web", [2]string{"200m", "100Mi"}, [2]string{"50m", "28Mi"})
	cs := web.Object["containers"].([]any)
	cs[0].(map[string]any)["name"], cs[1].(map[string]any)["name"] = "app", "sidecar"
	for _, o := range []*unstructured.Unstructured{web, podMetrics("a", "other", [2]string{"1", "1Gi"})} {
		require.NoError(t, fc.dyn.Tracker().Create(podMetricsGVR, o, o.GetNamespace()))
	}
	ref := stream.ObjectRef{Cluster: "dev", GVR: podGVR, Namespace: "a", Name: "web"}
	got, err := f.core.ContainerMetrics(context.Background(), ref)
	require.NoError(t, err)
	require.Equal(t, map[string]Usage{"app": {CPU: "200m", Memory: "100Mi"}, "sidecar": {CPU: "50m", Memory: "28Mi"}}, got)
	// Only this pod is asked for, not the namespace (the fake ignores fields).
	actions := fc.dyn.Actions()
	list, ok := actions[len(actions)-1].(k8stesting.ListAction)
	require.True(t, ok)
	require.Equal(t, "metadata.name=web", list.GetListRestrictions().Fields.String())

	// A pod metrics-server has not sampled yet is not an error.
	ref.Name = "new"
	got, err = f.core.ContainerMetrics(context.Background(), ref)
	require.NoError(t, err)
	require.Empty(t, got)
}
