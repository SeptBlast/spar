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
