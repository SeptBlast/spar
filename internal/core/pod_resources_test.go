package core

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/stream"
)

func ctr(name string, req, lim corev1.ResourceList) corev1.Container {
	return corev1.Container{Name: name, Resources: corev1.ResourceRequirements{Requests: req, Limits: lim}}
}

func sidecar(name string, req, lim corev1.ResourceList) corev1.Container {
	c := ctr(name, req, lim)
	always := corev1.ContainerRestartPolicyAlways
	c.RestartPolicy = &always
	return c
}

func podResourcesOf(t *testing.T, spec corev1.PodSpec) map[string]ResourceLine {
	t.Helper()
	f := newFixture(t)
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "default"}, Spec: spec}
	_, err := f.clusters["dev"].kube.CoreV1().Pods("default").Create(context.Background(), p, metav1.CreateOptions{})
	require.NoError(t, err)
	sum, err := f.core.PodResources(context.Background(), stream.ObjectRef{Cluster: "dev", GVR: podGVR, Namespace: "default", Name: "p"})
	require.NoError(t, err)
	out := map[string]ResourceLine{}
	for _, l := range sum.Lines {
		out[l.Name] = l
	}
	return out
}

func TestPodResourcesLineOrderAndMIGSeparate(t *testing.T) {
	f := newFixture(t)
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "default"}, Spec: corev1.PodSpec{Containers: []corev1.Container{
		ctr("a", rl("cpu", "1", "nvidia.com/gpu", "1", "nvidia.com/mig-1g.10gb", "2"), rl("nvidia.com/gpu", "1", "nvidia.com/mig-1g.10gb", "2")),
	}}}
	_, err := f.clusters["dev"].kube.CoreV1().Pods("default").Create(context.Background(), p, metav1.CreateOptions{})
	require.NoError(t, err)
	sum, err := f.core.PodResources(context.Background(), stream.ObjectRef{Cluster: "dev", GVR: podGVR, Namespace: "default", Name: "p"})
	require.NoError(t, err)
	var names []string
	for _, l := range sum.Lines {
		names = append(names, l.Name)
	}
	require.Equal(t, []string{"cpu", "memory", "ephemeral-storage", "nvidia.com/gpu", "nvidia.com/mig-1g.10gb"}, names)
	require.Equal(t, "1", sum.Lines[3].Requested)
	require.Equal(t, "", sum.Lines[3].Unit)
	require.Equal(t, "2", sum.Lines[4].Requested)
	require.Equal(t, "2", sum.Lines[4].Limits)
	require.Equal(t, "slices", sum.Lines[4].Unit)
	// No memory anywhere: nothing requested, and no limit is unbounded.
	require.Equal(t, "", sum.Lines[1].Requested)
	require.True(t, sum.Lines[1].LimitUnbounded)
	require.Equal(t, "", sum.Lines[1].Limits)
}

func TestPodResourcesNativeSidecarAddsToContainers(t *testing.T) {
	l := podResourcesOf(t, corev1.PodSpec{
		InitContainers: []corev1.Container{
			sidecar("sc", rl("nvidia.com/gpu", "2"), rl("nvidia.com/gpu", "2")),
			ctr("init", rl("nvidia.com/gpu", "4"), rl("nvidia.com/gpu", "4")),
		},
		Containers: []corev1.Container{ctr("a", rl("nvidia.com/gpu", "3"), rl("nvidia.com/gpu", "3"))},
	})
	// init 4 + sidecar 2 = 6 beats containers 3 + sidecar 2 = 5.
	require.Equal(t, "6", l["nvidia.com/gpu"].Requested)
	require.Equal(t, "6", l["nvidia.com/gpu"].Limits)
}

func TestPodResourcesSidecarDeclaredAfterInitDoesNotAddToIt(t *testing.T) {
	l := podResourcesOf(t, corev1.PodSpec{
		InitContainers: []corev1.Container{
			ctr("init", rl("nvidia.com/gpu", "4"), rl("nvidia.com/gpu", "4")),
			sidecar("sc", rl("nvidia.com/gpu", "2"), rl("nvidia.com/gpu", "2")),
		},
		Containers: []corev1.Container{ctr("a", rl("nvidia.com/gpu", "3"), rl("nvidia.com/gpu", "3"))},
	})
	require.Equal(t, "5", l["nvidia.com/gpu"].Requested)
}

func TestPodResourcesInitLargerThanContainerSum(t *testing.T) {
	l := podResourcesOf(t, corev1.PodSpec{
		InitContainers: []corev1.Container{ctr("init", rl("cpu", "3"), rl("cpu", "3"))},
		Containers: []corev1.Container{
			ctr("a", rl("cpu", "500m"), rl("cpu", "1")),
			ctr("b", rl("cpu", "1500m"), rl("cpu", "1")),
		},
	})
	require.Equal(t, "3", l["cpu"].Requested)
	require.Equal(t, "3", l["cpu"].Limits)
	require.False(t, l["cpu"].LimitUnbounded)
}

func TestPodResourcesPartialLimitsAreUnbounded(t *testing.T) {
	l := podResourcesOf(t, corev1.PodSpec{Containers: []corev1.Container{
		ctr("a", rl("cpu", "1", "memory", "1Gi"), rl("cpu", "2", "memory", "2Gi")),
		ctr("b", rl("cpu", "1", "memory", "1Gi"), rl("memory", "1Gi")),
	}})
	require.Equal(t, "2", l["cpu"].Requested)
	require.True(t, l["cpu"].LimitUnbounded)
	require.Equal(t, "", l["cpu"].Limits)
	require.False(t, l["memory"].LimitUnbounded)
	require.Equal(t, "3Gi", l["memory"].Limits)
}

func TestPodResourcesIncludesOverhead(t *testing.T) {
	l := podResourcesOf(t, corev1.PodSpec{
		Overhead:   rl("cpu", "250m", "memory", "64Mi"),
		Containers: []corev1.Container{ctr("a", rl("cpu", "1", "memory", "1Gi"), rl("cpu", "2", "memory", "1Gi"))},
	})
	require.Equal(t, "1250m", l["cpu"].Requested)
	require.Equal(t, "2250m", l["cpu"].Limits)
	require.Equal(t, "1088Mi", l["memory"].Requested)
	require.Equal(t, "1088Mi", l["memory"].Limits)
}

func TestPodResourcesNeverDials(t *testing.T) {
	f := newFixtureWith(t, false)
	_, err := f.core.PodResources(context.Background(), stream.ObjectRef{Cluster: "dev", GVR: podGVR, Namespace: "default", Name: "p"})
	require.Equal(t, apierr.Unreachable, codeOf(t, err))
	require.Equal(t, int64(0), f.dials.Load())
}

func TestPodResourcesPrefersSyncedInformerCache(t *testing.T) {
	pod := &corev1.Pod{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{Name: "cached", Namespace: "default"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{ctr("a", rl("cpu", "750m"), nil)}},
	}
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(pod)
	require.NoError(t, err)
	f := newFixture(t, &unstructured.Unstructured{Object: m})
	ref := stream.ObjectRef{Cluster: "dev", GVR: podGVR, Namespace: "default", Name: "cached"}
	// Not in the typed clientset and no informer yet: a typed Get, not_found.
	_, err = f.core.PodResources(context.Background(), ref)
	require.Equal(t, apierr.NotFound, codeOf(t, err))

	id, err := f.core.SubscribeObject(context.Background(), ref)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.core.Unsubscribe(context.Background(), id) })
	sum, err := f.core.PodResources(context.Background(), ref)
	require.NoError(t, err)
	require.Equal(t, "750m", sum.Lines[0].Requested)
}
