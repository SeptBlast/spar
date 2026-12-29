//go:build e2e

package e2e

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

// distroless has one static binary and no shell.
const distroless = "registry.k8s.io/pause:3.10"

// expect types command into the session until its output shows want.
func (e *env) expect(t *testing.T, id, command, want string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, data, closed := e.ev.session(id)
		if closed != nil {
			return true
		}
		if strings.Contains(data, "Attached.") {
			_ = e.core.SessionInput(context.Background(), id, command+"\n")
		}
		return strings.Contains(data, want)
	}, 3*time.Minute, time.Second)
	_, data, closed := e.ev.session(id)
	require.Contains(t, data, want, "closed: %+v", closed)
}

func TestE2EDebugDistroless(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	_, err := e.kube.CoreV1().Pods(e.ns).Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "distroless"},
		Spec: corev1.PodSpec{
			TerminationGracePeriodSeconds: new(int64),
			Containers:                    []corev1.Container{{Name: "c", Image: distroless}},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		p, err := e.kube.CoreV1().Pods(e.ns).Get(ctx, "distroless", metav1.GetOptions{})
		return err == nil && p.Status.Phase == corev1.PodRunning
	}, 3*time.Minute, time.Second)

	id, err := e.core.OpenDebug(ctx, ops.DebugRequest{Cluster: e.id, Namespace: e.ns, Pod: "distroless", Target: "c", Image: busybox})
	require.NoError(t, err)
	defer func() { _ = e.core.CloseSession(ctx, id) }()
	e.expect(t, id, "echo spar-$((1+1))-ok", "spar-2-ok")
}

func TestE2ENodeShell(t *testing.T) {
	ctx := context.Background()
	nodes := func(e *env) stream.ObjectRef {
		list, err := e.kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{LabelSelector: "!node-role.kubernetes.io/control-plane"})
		require.NoError(t, err)
		require.NotEmpty(t, list.Items)
		return stream.ObjectRef{Cluster: e.id, GVR: resources.GVR{Version: "v1", Resource: "nodes"}, Name: list.Items[0].Name}
	}
	shells := func(e *env) []corev1.Pod {
		list, err := e.kube.CoreV1().Pods("kube-system").List(ctx, metav1.ListOptions{LabelSelector: "spar.dev/node-shell=true"})
		require.NoError(t, err)
		return list.Items
	}

	disabled := setup(t)
	_, err := disabled.core.OpenNodeShell(ctx, nodes(disabled))
	require.ErrorContains(t, err, "not enabled")

	e := setup(t, config.ClusterTags{NodeShell: true})
	node := nodes(e)
	id, err := e.core.OpenNodeShell(ctx, node)
	require.NoError(t, err)
	// The host's hostname, from inside the host's namespaces.
	e.expect(t, id, "echo host=$(hostname)", "host="+node.Name)
	require.NoError(t, e.core.CloseSession(ctx, id))
	require.Eventually(t, func() bool { return len(shells(e)) == 0 }, time.Minute, time.Second, "the pod was left behind")

	// A shell this install lost (here: its pod recreated behind its back) is
	// removed on the next connect; another install's is not.
	id, err = e.core.OpenNodeShell(ctx, node)
	require.NoError(t, err)
	owner := shells(e)[0].Labels["spar.dev/owner"]
	require.NoError(t, e.core.CloseSession(ctx, id))
	require.Eventually(t, func() bool { return len(shells(e)) == 0 }, time.Minute, time.Second)
	for name, by := range map[string]string{"spar-e2e-orphan": owner, "spar-e2e-theirs": "0123456789abcdef0123456789abcdef"} {
		_, err := e.kube.CoreV1().Pods("kube-system").Create(ctx, &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"spar.dev/node-shell": "true", "spar.dev/owner": by}},
			Spec: corev1.PodSpec{
				NodeName:                      node.Name,
				TerminationGracePeriodSeconds: new(int64),
				Containers:                    []corev1.Container{{Name: "c", Image: busybox, Command: []string{"sleep", "600"}}},
			},
		}, metav1.CreateOptions{})
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = e.kube.CoreV1().Pods("kube-system").Delete(context.Background(), name, metav1.DeleteOptions{GracePeriodSeconds: new(int64)})
		})
	}
	require.NoError(t, e.core.DisconnectCluster(ctx, e.id))
	require.NoError(t, e.core.ConnectCluster(ctx, e.id))
	require.Eventually(t, func() bool {
		left := shells(e)
		return len(left) == 1 && left[0].Name == "spar-e2e-theirs"
	}, time.Minute, time.Second)
}

func TestE2EMultiLogsFollowARollout(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	labels := map[string]string{"app": "multi"}
	deployments := e.kube.AppsV1().Deployments(e.ns)
	_, err := deployments.Create(ctx, &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "multi"},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					TerminationGracePeriodSeconds: new(int64),
					Containers:                    []corev1.Container{{Name: "c", Image: busybox, Command: []string{"sh", "-c", "while true; do echo tick; sleep 1; done"}}},
				},
			},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	id, err := e.core.OpenMultiLogs(ctx, ops.MultiLogsRequest{Cluster: e.id, Namespace: e.ns, Resource: "deployments", Name: "multi", Follow: true})
	require.NoError(t, err)
	defer func() { _ = e.core.CloseSession(ctx, id) }()
	sources := func() map[string]bool {
		e.ev.mu.Lock()
		defer e.ev.mu.Unlock()
		out := map[string]bool{}
		for _, ev := range e.ev.events {
			if ev.SessionID == id && len(ev.Lines) > 0 {
				out[ev.Source] = true
			}
		}
		return out
	}
	require.Eventually(t, func() bool { return len(sources()) == 1 }, 3*time.Minute, time.Second)

	require.NoError(t, e.core.Rollout(ctx, stream.ObjectRef{Cluster: e.id, GVR: resources.GVR{Group: "apps", Version: "v1", Resource: "deployments"}, Namespace: e.ns, Name: "multi"}, "restart", 0))
	require.Eventually(t, func() bool { return len(sources()) == 2 }, 3*time.Minute, time.Second, "the new pod did not join")
}
