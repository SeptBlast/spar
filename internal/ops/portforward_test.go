package ops

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/SeptBlast/spar/internal/apierr"
)

func readyPod(name string, ready bool, ports ...corev1.ContainerPort) *corev1.Pod {
	st := corev1.ConditionFalse
	if ready {
		st = corev1.ConditionTrue
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ml", Name: name, Labels: map[string]string{"app": "api"}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Ports: ports}}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: st}}},
	}
}

func TestResolveServiceToReadyPodAndNamedPort(t *testing.T) {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ml", Name: "api"},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{"app": "api"},
			Ports:    []corev1.ServicePort{{Port: 80, TargetPort: intstr.FromString("http")}},
		},
	}
	kube := fake.NewClientset(svc,
		readyPod("api-0", false, corev1.ContainerPort{Name: "http", ContainerPort: 8080}),
		readyPod("api-1", true, corev1.ContainerPort{Name: "http", ContainerPort: 8080}))
	got, err := resolveTarget(context.Background(), kube, PortForwardRequest{Namespace: "ml", Kind: "service", Name: "api", Port: 80})
	require.NoError(t, err)
	assert.Equal(t, target{pod: "api-1", port: 8080}, got, "the ready pod, named port mapped")

	_, err = resolveTarget(context.Background(), kube, PortForwardRequest{Namespace: "ml", Kind: "service", Name: "api", Port: 81})
	assert.Equal(t, apierr.Invalid, apierr.As(err).Code)
}

// The first connection is returned; a lost connection reconnects (to a
// re-resolved pod) on the same local port and is reported; Stop ends it.
func TestPortForwardReconnectsOnSameLocalPort(t *testing.T) {
	var mu sync.Mutex
	var events []PortForward
	p := NewPortForwards(func(f PortForward) {
		mu.Lock()
		events = append(events, f)
		mu.Unlock()
	})
	pods := []string{"api-1", "api-2"}
	n := 0
	resolve := func(context.Context) (target, error) {
		mu.Lock()
		defer mu.Unlock()
		pod := pods[min(n, len(pods)-1)]
		n++
		return target{pod: pod, port: 8080}, nil
	}
	lose := make(chan struct{})
	var locals []int
	dial := func(ctx context.Context, tg target, local int, ready chan<- int, stop <-chan struct{}) error {
		mu.Lock()
		locals = append(locals, local)
		mu.Unlock()
		if local == 0 {
			local = 43210
		}
		ready <- local
		select {
		case <-lose:
			return nil // connection ended
		case <-stop:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
	f, err := p.start(context.Background(), PortForwardRequest{Cluster: "c1", Namespace: "ml", Kind: "service", Name: "api", Port: 80}, resolve, dial)
	require.NoError(t, err)
	assert.Equal(t, 43210, f.LocalPort)
	assert.Equal(t, "api-1", f.Pod)
	assert.Equal(t, "active", f.State)
	require.Len(t, p.List(), 1)

	close(lose)
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, e := range events {
			if e.State == "active" && e.Pod == "api-2" {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)
	mu.Lock()
	assert.Equal(t, 0, locals[0])
	assert.Equal(t, 43210, locals[1], "reconnect keeps the bound local port")
	assert.Equal(t, "reconnecting", events[0].State)
	mu.Unlock()

	require.NoError(t, p.Stop(f.ID))
	assert.Empty(t, p.List())
	assert.Equal(t, apierr.NotFound, apierr.As(p.Stop(f.ID)).Code)
}

func TestPortForwardFirstFailureIsReturned(t *testing.T) {
	p := NewPortForwards(nil)
	_, err := p.start(context.Background(), PortForwardRequest{Namespace: "ml", Kind: "pod", Name: "x", Port: 80},
		func(context.Context) (target, error) { return target{}, apierr.New(apierr.NotFound, "pod x not found") },
		nil)
	assert.Equal(t, apierr.NotFound, apierr.As(err).Code)
	assert.Empty(t, p.List())

	_, err = p.start(context.Background(), PortForwardRequest{Namespace: "ml", Kind: "pod", Name: "x", Port: 0}, nil, nil)
	assert.Equal(t, apierr.Invalid, apierr.As(err).Code)
}
