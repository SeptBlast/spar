//go:build envtest

package envtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

// envtest runs no kubelet: a terminal never attaches here. What is checked is
// what the API server is asked to store, and that nothing is left behind.

func TestEnvtestDebugEphemeralContainer(t *testing.T) {
	ctx := context.Background()
	ns := createNamespace(t, "debug")
	b := adminBackend(t, backendOpts{})
	_, err := adminKube.CoreV1().Pods(ns).Create(ctx, podSpec("p1", nil), metav1.CreateOptions{})
	require.NoError(t, err)

	id, err := b.core.OpenDebug(ctx, ops.DebugRequest{Cluster: b.id, Namespace: ns, Pod: "p1", Target: "c", Command: []string{"sh"}})
	require.NoError(t, err)
	defer func() { _ = b.core.CloseSession(ctx, id) }()

	pod, err := adminKube.CoreV1().Pods(ns).Get(ctx, "p1", metav1.GetOptions{})
	require.NoError(t, err)
	require.Len(t, pod.Spec.EphemeralContainers, 1)
	got := pod.Spec.EphemeralContainers[0]
	assert.Equal(t, "busybox", got.Image)
	assert.Equal(t, "c", got.TargetContainerName)
	assert.True(t, got.TTY && got.Stdin && got.StdinOnce)
}

func TestEnvtestNodeShellPodAndOrphanCleanup(t *testing.T) {
	ctx := context.Background()
	b := adminBackend(t, backendOpts{tags: config.ClusterTags{NodeShell: true}})
	_, err := adminKube.CoreV1().Nodes().Create(ctx, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "shell-node"}}, metav1.CreateOptions{})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = adminKube.CoreV1().Nodes().Delete(context.Background(), "shell-node", metav1.DeleteOptions{})
	})
	node := stream.ObjectRef{Cluster: b.id, GVR: resources.GVR{Version: "v1", Resource: "nodes"}, Name: "shell-node"}
	pods := adminKube.CoreV1().Pods("kube-system")
	shells := func() []corev1.Pod {
		list, err := pods.List(ctx, metav1.ListOptions{LabelSelector: "spar.dev/node-shell=true"})
		require.NoError(t, err)
		return list.Items
	}

	id, err := b.core.OpenNodeShell(ctx, node)
	require.NoError(t, err)
	open := shells()
	require.Len(t, open, 1)
	assert.Equal(t, "shell-node", open[0].Spec.NodeName)
	owner := open[0].Labels["spar.dev/owner"]
	require.NotEmpty(t, owner)
	require.NoError(t, b.core.CloseSession(ctx, id))
	require.Eventually(t, func() bool { return len(shells()) == 0 }, 10*time.Second, 50*time.Millisecond)

	// Disconnecting deletes an open shell's pod too.
	_, err = b.core.OpenNodeShell(ctx, node)
	require.NoError(t, err)
	require.NoError(t, b.core.DisconnectCluster(ctx, b.id))
	require.Eventually(t, func() bool { return len(shells()) == 0 }, 10*time.Second, 50*time.Millisecond)
	require.NoError(t, b.core.ConnectCluster(ctx, b.id))

	// What a crash leaves behind, next to another install's live shell.
	for name, by := range map[string]string{"orphan": owner, "theirs": "0123456789abcdef0123456789abcdef"} {
		p := podSpec(name, map[string]string{"spar.dev/node-shell": "true", "spar.dev/owner": by})
		p.Spec.NodeName = "shell-node"
		_, err := pods.Create(ctx, p, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	t.Cleanup(func() {
		_ = pods.Delete(context.Background(), "theirs", metav1.DeleteOptions{GracePeriodSeconds: new(int64)})
	})
	require.NoError(t, b.core.DisconnectCluster(ctx, b.id))
	require.NoError(t, b.core.ConnectCluster(ctx, b.id))
	require.Eventually(t, func() bool {
		_, err := pods.Get(ctx, "orphan", metav1.GetOptions{})
		return apierrors.IsNotFound(err)
	}, 10*time.Second, 50*time.Millisecond)
	_, err = pods.Get(ctx, "theirs", metav1.GetOptions{})
	require.NoError(t, err)
}
