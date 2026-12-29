//go:build e2e

package e2e

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/SeptBlast/spar/internal/forward"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

// TestE2EPortForwardSurvivesRolloutRestart forwards to a Service and restarts
// its Deployment: the same local port serves the new pod.
func TestE2EPortForwardSurvivesRolloutRestart(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	labels := map[string]string{"app": "web"}
	_, err := e.kube.AppsV1().Deployments(e.ns).Create(ctx, &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					TerminationGracePeriodSeconds: new(int64(1)),
					Containers: []corev1.Container{{
						Name: "c", Image: busybox,
						Command:        []string{"sh", "-c", "mkdir /www && hostname >/www/index.html && exec httpd -f -p 8080 -h /www"},
						Ports:          []corev1.ContainerPort{{Name: "http", ContainerPort: 8080}},
						ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(8080)}}, PeriodSeconds: 1},
					}},
				},
			},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = e.kube.CoreV1().Services(e.ns).Create(ctx, &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec:       corev1.ServiceSpec{Selector: labels, Ports: []corev1.ServicePort{{Name: "web", Port: 80, TargetPort: intstr.FromString("http")}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	req := forward.Request{Cluster: e.id, Namespace: e.ns, Kind: forward.KindService, Name: "web", Port: "web"}
	var fw forward.Forward
	require.Eventually(t, func() bool {
		fw, err = e.core.StartPortForward(ctx, req)
		return err == nil
	}, 3*time.Minute, time.Second, "no ready pod")
	require.True(t, strings.HasPrefix(fw.Address, "127.0.0.1:"), fw.Address)

	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	// get is the pod that answered, or "".
	get := func() string {
		resp, err := client.Get("http://" + fw.Address)
		if err != nil {
			return ""
		}
		defer func() { _ = resp.Body.Close() }()
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != http.StatusOK {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	var before string
	require.Eventually(t, func() bool { before = get(); return before != "" }, time.Minute, 500*time.Millisecond)

	ref := stream.ObjectRef{Cluster: e.id, GVR: resources.GVR{Group: "apps", Version: "v1", Resource: "deployments"}, Namespace: e.ns, Name: "web"}
	require.NoError(t, e.core.Rollout(ctx, ref, "restart", 0))

	var after string
	require.Eventually(t, func() bool {
		after = get()
		return after != "" && after != before
	}, 3*time.Minute, 500*time.Millisecond, "the forward did not reach a new pod")
	list, err := e.core.ListPortForwards(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, forward.Active, list[0].State)
	require.Equal(t, after, list[0].Pod)
	require.Equal(t, fw.Address, list[0].Address)

	require.NoError(t, e.core.StopPortForward(ctx, fw.ID))
	require.Empty(t, get())
}
