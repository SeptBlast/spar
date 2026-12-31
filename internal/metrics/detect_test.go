package metrics

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/config"
)

func svc(ns, name string, labels map[string]string, ports ...corev1.ServicePort) *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: labels},
		Spec:       corev1.ServiceSpec{Ports: ports},
	}
}

func port(name string, n int32) corev1.ServicePort { return corev1.ServicePort{Name: name, Port: n} }

var (
	operated = map[string]string{"operated-prometheus": "true"}
	named    = map[string]string{"app.kubernetes.io/name": "prometheus"}
	chart    = map[string]string{"app": "prometheus", "component": "server"}
)

func found(ns, name, p, scheme string) config.MetricsSource {
	return config.MetricsSource{Mode: ModeService, Namespace: ns, Service: name, Port: p, Scheme: scheme}
}

func TestDetect(t *testing.T) {
	for _, tc := range []struct {
		name     string
		services []runtime.Object
		want     []config.MetricsSource
	}{
		{"none", []runtime.Object{svc("m", "grafana", nil, port("web", 3000))}, nil},
		{"operated wins over later rules", []runtime.Object{
			svc("monitoring", "prometheus-operated", operated, port("reloader-web", 8080), port("web", 9090)),
			svc("other", "prom", named, port("http", 80)),
		}, []config.MetricsSource{found("monitoring", "prometheus-operated", "web", "")}},
		{"name label", []runtime.Object{
			svc("m", "prom", named, port("metrics", 8080), port("http", 80)),
			svc("m", "server", chart, port("", 80)),
		}, []config.MetricsSource{found("m", "prom", "http", "")}},
		{"app and component", []runtime.Object{
			svc("m", "server", chart, port("", 80)),
			svc("m", "am", map[string]string{"app": "prometheus", "component": "alertmanager"}, port("", 80)),
		}, []config.MetricsSource{found("m", "server", "80", "")}},
		{"https and 9090", []runtime.Object{svc("m", "prom", named, port("x", 1), port("https", 9090))},
			[]config.MetricsSource{found("m", "prom", "https", "https")}},
		{"long port name", []runtime.Object{svc("m", "prometheus-operated", operated, port("prometheus-http-web", 9090))},
			[]config.MetricsSource{found("m", "prometheus-operated", "prometheus-http-web", "")}},
		{"two", []runtime.Object{
			svc("b", "prometheus-operated", operated, port("web", 9090)),
			svc("a", "prometheus-operated", operated, port("web", 9090)),
		}, []config.MetricsSource{found("a", "prometheus-operated", "web", ""), found("b", "prometheus-operated", "web", "")}},
		{"no ports", []runtime.Object{svc("m", "prom", named)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, searched, err := Detect(context.Background(), fake.NewClientset(tc.services...), []string{"m"})
			require.NoError(t, err)
			assert.Nil(t, searched, "the whole cluster was listed")
			assert.Equal(t, tc.want, got)
			for _, src := range got {
				assert.NoError(t, Validate(src), "a detected source can be used")
			}
		})
	}
}

func TestDetect_ForbiddenClusterWideFallsBackToScopes(t *testing.T) {
	kube := fake.NewClientset(
		svc("team", "prom", named, port("web", 9090)),
		svc("hidden", "prom", named, port("web", 9090)),
	)
	deny := apierrors.NewForbidden(schema.GroupResource{Resource: "services"}, "", errors.New("rbac"))
	kube.PrependReactor("list", "services", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.GetNamespace() == "team" {
			return false, nil, nil
		}
		return true, nil, deny
	})
	got, searched, err := Detect(context.Background(), kube, []string{"team", "locked"})
	require.NoError(t, err)
	assert.Equal(t, []string{"team", "locked"}, searched)
	assert.Equal(t, []config.MetricsSource{found("team", "prom", "web", "")}, got)

	_, _, err = Detect(context.Background(), kube, []string{"locked"})
	assert.True(t, apierrors.IsForbidden(err), "%v", err)
	_, _, err = Detect(context.Background(), kube, nil)
	assert.True(t, apierrors.IsForbidden(err), "%v", err)
}
