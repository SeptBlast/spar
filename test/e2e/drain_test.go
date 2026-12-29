//go:build e2e

package e2e

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/SeptBlast/spar/internal/core"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

// TestE2EDrainWorker drains the kind worker node and uncordons it again.
func TestE2EDrainWorker(t *testing.T) {
	e := setup(t)
	ctx := context.Background()

	workers, err := e.kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{LabelSelector: "!node-role.kubernetes.io/control-plane"})
	require.NoError(t, err)
	require.NotEmpty(t, workers.Items, "no worker node: recreate the cluster from test/e2e/kind.yaml")
	node := workers.Items[0].Name
	ref := stream.ObjectRef{Cluster: e.id, GVR: resources.GVR{Version: "v1", Resource: "nodes"}, Name: node}
	t.Cleanup(func() { require.NoError(t, e.core.Cordon(context.Background(), ref, false)) })

	labels := map[string]string{"app": "drain"}
	_, err = e.kube.AppsV1().Deployments(e.ns).Create(ctx, &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "drain"},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					TerminationGracePeriodSeconds: new(int64),
					NodeSelector:                  map[string]string{"kubernetes.io/hostname": node},
					Containers:                    []corev1.Container{{Name: "c", Image: busybox, Command: []string{"sleep", "3600"}}},
				},
			},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	var pod string
	require.Eventually(t, func() bool {
		list, err := e.kube.CoreV1().Pods(e.ns).List(ctx, metav1.ListOptions{LabelSelector: "app=drain"})
		if err != nil || len(list.Items) != 1 || list.Items[0].Status.Phase != corev1.PodRunning {
			return false
		}
		pod = list.Items[0].Name
		return true
	}, 3*time.Minute, time.Second, "the pod did not start on %s", node)

	// Force and DeleteEmptyDirData cover leftovers of the other tests.
	opts := core.DrainOptions{IgnoreDaemonSets: true, Force: true, DeleteEmptyDirData: true, GracePeriodSeconds: -1, TimeoutSeconds: 120}
	plan, err := e.core.DrainPreview(ctx, ref, opts)
	require.NoError(t, err)
	require.Condition(t, func() bool {
		for _, p := range plan.Evict {
			if p.Namespace == e.ns && p.Name == pod {
				return true
			}
		}
		return false
	}, "pod %s not in the plan: %+v", pod, plan)

	id, err := e.core.Drain(ctx, ref, opts)
	require.NoError(t, err)
	// The condition runs off the test goroutine, so it only waits.
	require.Eventually(t, func() bool {
		_, _, closed := e.ev.session(id)
		return closed != nil
	}, 3*time.Minute, 500*time.Millisecond)
	lines, _, closed := e.ev.session(id)
	require.Nil(t, closed.Error, "drain failed: %v; lines: %v", closed.Error, lines)
	require.Contains(t, lines, "evicted "+e.ns+"/"+pod)
	require.Contains(t, lines, "drained")
	n, err := e.kube.CoreV1().Nodes().Get(ctx, node, metav1.GetOptions{})
	require.NoError(t, err)
	require.True(t, n.Spec.Unschedulable)
}
