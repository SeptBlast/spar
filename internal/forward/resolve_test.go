package forward

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/SeptBlast/spar/internal/apierr"
)

func endpoint(pod string, ready, terminating bool) discoveryv1.Endpoint {
	return discoveryv1.Endpoint{
		Conditions: discoveryv1.EndpointConditions{Ready: &ready, Terminating: &terminating},
		TargetRef:  &corev1.ObjectReference{Kind: "Pod", Name: pod},
	}
}

// slice is a slice of service web whose "web" port resolved to target.
func slice(name string, target int32, eps ...discoveryv1.Endpoint) *discoveryv1.EndpointSlice {
	return &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", Labels: map[string]string{discoveryv1.LabelServiceName: "web"}},
		Ports: []discoveryv1.EndpointPort{
			{Name: new("metrics"), Port: new(int32(9000))},
			{Name: new("web"), Port: new(target)},
		},
		Endpoints: eps,
	}
}

func webService() *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "ns"},
		Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{
			{Name: "web", Port: 80, TargetPort: intstr.FromString("http")},
			{Name: "metrics", Port: 9000},
			{Name: "dns", Port: 53, Protocol: corev1.ProtocolUDP},
		}},
	}
}

func TestResolveService(t *testing.T) {
	kube := fake.NewClientset(webService(),
		// Two slices whose named target port resolved to different numbers.
		slice("web-1", 8080, endpoint("old", true, true), endpoint("notready", false, false), endpoint("c", true, false)),
		slice("web-2", 8081, endpoint("b", true, false)),
	)
	target := Target{Namespace: "ns", Kind: KindService, Name: "web", Port: "80"}
	resolve := func(port, prefer string) (Backend, error) {
		tg := target
		tg.Port = port
		return Resolve(context.Background(), kube, tg, Backend{Pod: prefer})
	}

	b, err := resolve("80", "")
	require.NoError(t, err)
	assert.Equal(t, Backend{Pod: "b", Port: 8081}, b)
	// By name, and the current pod is kept while it is ready.
	b, err = resolve("web", "c")
	require.NoError(t, err)
	assert.Equal(t, Backend{Pod: "c", Port: 8080}, b)
	// A terminating pod is replaced.
	b, err = resolve("80", "old")
	require.NoError(t, err)
	assert.Equal(t, "b", b.Pod)

	for _, port := range []string{"81", "53", "nope"} {
		_, err = resolve(port, "")
		require.Error(t, err, port)
		assert.Equal(t, apierr.Invalid, apierr.As(err).Code, port)
	}
}

func TestResolveServiceWithoutReadyPods(t *testing.T) {
	kube := fake.NewClientset(webService(), slice("web-1", 8080, endpoint("a", false, false)))
	_, err := Resolve(context.Background(), kube, Target{Namespace: "ns", Kind: KindService, Name: "web", Port: "80"}, Backend{Pod: "a", UID: "gone"})
	require.Error(t, err)
	assert.Equal(t, apierr.NotFound, apierr.As(err).Code)
	assert.Contains(t, err.Error(), "no ready pod")
}

func TestResolveExternalNameService(t *testing.T) {
	svc := webService()
	svc.Spec.Type = corev1.ServiceTypeExternalName
	svc.Spec.ExternalName = "db.example.com"
	kube := fake.NewClientset(svc)
	_, err := Resolve(context.Background(), kube, Target{Namespace: "ns", Kind: KindService, Name: "web", Port: "80"}, Backend{})
	require.Error(t, err)
	assert.Equal(t, apierr.Invalid, apierr.As(err).Code)
	assert.Contains(t, err.Error(), "ExternalName")
}

func readyPod(name string, ready corev1.ConditionStatus) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", Labels: map[string]string{"app": "web"}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 8080}}}}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}}},
	}
}

func TestResolvePodAndWorkload(t *testing.T) {
	pending := readyPod("pending", corev1.ConditionFalse)
	pending.Status.Phase = corev1.PodPending
	kube := fake.NewClientset(pending, readyPod("a", corev1.ConditionFalse), readyPod("b", corev1.ConditionTrue),
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "ns"},
			Spec:       appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}}},
		})
	ctx := context.Background()

	// A pod that is not ready can still be forwarded to, by name or number.
	for _, port := range []string{"http", "8080"} {
		b, err := Resolve(ctx, kube, Target{Namespace: "ns", Kind: KindPod, Name: "a", Port: port}, Backend{})
		require.NoError(t, err)
		assert.Equal(t, Backend{Pod: "a", Port: 8080}, b)
	}
	_, err := Resolve(ctx, kube, Target{Namespace: "ns", Kind: KindPod, Name: "pending", Port: "8080"}, Backend{})
	assert.Equal(t, apierr.NotFound, apierr.As(err).Code)
	_, err = Resolve(ctx, kube, Target{Namespace: "ns", Kind: KindPod, Name: "a", Port: "grpc"}, Backend{})
	assert.Equal(t, apierr.Invalid, apierr.As(err).Code)

	b, err := Resolve(ctx, kube, Target{Namespace: "ns", Kind: KindDeployment, Name: "web", Port: "http"}, Backend{Pod: "a"})
	require.NoError(t, err)
	assert.Equal(t, Backend{Pod: "b", Port: 8080}, b)
}

func TestStorePermissionsAndRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "spar")
	require.NoError(t, os.Mkdir(dir, 0o755))
	s := NewStore(dir)
	got, err := s.List()
	require.NoError(t, err)
	assert.Empty(t, got)

	e := Entry{File: "/k", Context: "dev", Namespace: "ns", Kind: KindService, Name: "web", Port: "80", LocalPort: 8080}
	saved, err := s.Add(e)
	require.NoError(t, err)
	require.NotEmpty(t, saved.ID)
	again, err := s.Add(e)
	require.NoError(t, err)
	assert.Equal(t, saved, again, "the same forward is saved once")

	fi, err := os.Stat(filepath.Join(dir, savedFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	di, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), di.Mode().Perm())

	read, err := NewStore(dir).Get(saved.ID)
	require.NoError(t, err)
	assert.Equal(t, saved, read)
	_, err = s.Delete(saved.ID)
	require.NoError(t, err)
	_, err = s.Get(saved.ID)
	assert.Equal(t, apierr.NotFound, apierr.As(err).Code)
	left, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, left, 1, "no temp files")
}

func TestStoreNeverOverwritesAFileItCannotRead(t *testing.T) {
	for name, content := range map[string]string{"corrupt": "{", "newer": `{"version":2,"forwards":[]}`} {
		dir := t.TempDir()
		path := filepath.Join(dir, savedFile)
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		_, err := NewStore(dir).Add(Entry{Context: "dev"})
		require.Error(t, err, name)
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, content, string(b), name)
	}
}

func TestReadinessFlapKeepsTheSamePod(t *testing.T) {
	ep := endpoint("a", false, false)
	ep.TargetRef.UID = "1"
	unready := readyPod("a", corev1.ConditionFalse)
	unready.UID = "1"
	kube := fake.NewClientset(webService(), slice("web-1", 8080, ep), unready,
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "ns"},
			Spec:       appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}}},
		})
	for kind, port := range map[string]string{KindService: "web", KindDeployment: "http"} {
		target := Target{Namespace: "ns", Kind: kind, Name: "web", Port: port}
		b, err := Resolve(context.Background(), kube, target, Backend{Pod: "a", UID: "1", Port: 8080})
		require.NoError(t, err, kind)
		assert.Equal(t, "a", b.Pod, kind)
		// A new pod of the same name, or a first connection, needs it ready.
		for _, prefer := range []Backend{{}, {Pod: "a", UID: "0"}} {
			_, err = Resolve(context.Background(), kube, target, prefer)
			assert.Equal(t, apierr.NotFound, apierr.As(err).Code, kind)
		}
	}
}

// A rollout pod without the named port must not displace a flapping pod that
// still serves it.
func TestAnotherPodsMissingPortDoesNotDropThePreferredOne(t *testing.T) {
	old := readyPod("a", corev1.ConditionFalse)
	old.UID = "1"
	next := readyPod("b", corev1.ConditionFalse)
	next.Spec.Containers[0].Ports = nil
	kube := fake.NewClientset(old, next, &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "ns"},
		Spec:       appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}}},
	})
	target := Target{Namespace: "ns", Kind: KindDeployment, Name: "web", Port: "http"}
	b, err := Resolve(context.Background(), kube, target, Backend{Pod: "a", UID: "1", Port: 8080})
	require.NoError(t, err)
	assert.Equal(t, Backend{Pod: "a", UID: "1", Port: 8080}, b)
	// Without a pod to keep, the missing port is still the answer.
	_, err = Resolve(context.Background(), kube, target, Backend{})
	assert.Equal(t, apierr.Invalid, apierr.As(err).Code)
}
