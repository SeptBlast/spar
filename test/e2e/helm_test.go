//go:build e2e

package e2e

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/SeptBlast/spar/internal/core"
	"github.com/SeptBlast/spar/internal/helm/helmtest"
)

// TestE2EHelm installs, upgrades and rolls back the test chart, waiting for
// its pods each time.
func TestE2EHelm(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	srv := helmtest.Repo(t, "../testdata/charts/spar-test", "0.1.0", "0.2.0")
	require.NoError(t, e.core.HelmAddRepo(ctx, core.HelmRepoSpec{Name: "local", URL: srv.URL}))

	done := func(id string, err error) {
		t.Helper()
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			_, _, closed := e.ev.session(id)
			return closed != nil
		}, 3*time.Minute, 500*time.Millisecond)
		lines, _, closed := e.ev.session(id)
		require.Nil(t, closed.Error, "helm failed: %v; lines: %v", closed.Error, lines)
		require.Contains(t, lines, "done")
	}
	ready := func(n int32) {
		t.Helper()
		d, err := e.kube.AppsV1().Deployments(e.ns).Get(ctx, "app-web", metav1.GetOptions{})
		require.NoError(t, err)
		require.Equal(t, n, *d.Spec.Replicas)
		require.Equal(t, n, d.Status.ReadyReplicas, "the action waited for the pods")
	}

	done(e.core.HelmInstall(ctx, core.HelmInstallRequest{
		Cluster: e.id, Namespace: e.ns, Release: "app", Chart: "local/spar-test", Version: "0.1.0", Wait: true,
	}))
	ready(1)
	done(e.core.HelmUpgrade(ctx, core.HelmUpgradeRequest{
		Cluster: e.id, Namespace: e.ns, Release: "app", Chart: "local/spar-test",
		Values: "replicas: 2\n", ResetValues: true, Wait: true,
	}))
	ready(2)
	// A rollback waits for hooks only, like helm rollback without --wait.
	done(e.core.HelmRollback(ctx, e.id, e.ns, "app", 1, core.ActionOptions{}))
	require.Eventually(t, func() bool {
		d, err := e.kube.AppsV1().Deployments(e.ns).Get(ctx, "app-web", metav1.GetOptions{})
		return err == nil && *d.Spec.Replicas == 1 && d.Status.ReadyReplicas == 1
	}, 2*time.Minute, time.Second)
	history, err := e.core.HelmHistory(ctx, e.id, e.ns, "app")
	require.NoError(t, err)
	require.Len(t, history, 3)
	done(e.core.HelmUninstall(ctx, e.id, e.ns, "app", core.HelmUninstallOptions{}))
}
