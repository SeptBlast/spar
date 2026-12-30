//go:build envtest

package envtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/SeptBlast/spar/internal/core"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/helm/helmtest"
)

// sessionDone waits for a Helm session to close without an error.
func sessionDone(t *testing.T, ev *collector, id string, err error) {
	t.Helper()
	require.NoError(t, err)
	var closed event.Event
	require.Eventually(t, func() bool {
		ev.mu.Lock()
		defer ev.mu.Unlock()
		for _, e := range ev.events {
			if e.SessionID == id && e.Type == "session-closed" {
				closed = e
				return true
			}
		}
		return false
	}, time.Minute, 20*time.Millisecond)
	require.Nil(t, closed.Error)
}

// Install, upgrade with a preview, history, rollback and uninstall against a
// real API server, with releases stored in Secrets.
func TestEnvtestHelmLifecycle(t *testing.T) {
	ctx := context.Background()
	ns := createNamespace(t, "helm")
	b := adminBackend(t, backendOpts{})
	srv := helmtest.Repo(t, "../testdata/charts/spar-test", "0.1.0", "0.2.0")
	require.NoError(t, b.core.HelmAddRepo(ctx, core.HelmRepoSpec{Name: "local", URL: srv.URL}))
	deployment := func() (*appsv1.Deployment, error) {
		return adminKube.AppsV1().Deployments(ns).Get(ctx, "app-web", metav1.GetOptions{})
	}
	replicas := func() int32 {
		d, err := deployment()
		require.NoError(t, err)
		return *d.Spec.Replicas
	}

	install := core.HelmInstallRequest{Cluster: b.id, Namespace: ns, Release: "app", Chart: "local/spar-test", Version: "0.1.0"}
	plan, err := b.core.HelmInstallPreview(ctx, install)
	require.NoError(t, err)
	assert.Len(t, plan.Changes, 2)
	_, err = deployment()
	require.True(t, apierrors.IsNotFound(err), "a preview creates nothing: %v", err)

	id, err := b.core.HelmInstall(ctx, install)
	sessionDone(t, b.ev, id, err)
	assert.EqualValues(t, 1, replicas())

	upgrade := core.HelmUpgradeRequest{
		Cluster: b.id, Namespace: ns, Release: "app", Chart: "local/spar-test",
		Values: "replicas: 3\nservice: {enabled: true}\n", ResetValues: true,
	}
	plan, err = b.core.HelmUpgradePreview(ctx, upgrade)
	require.NoError(t, err)
	assert.Equal(t, "0.2.0", plan.ChartVersion)
	assert.Len(t, plan.Changes, 2)
	assert.EqualValues(t, 1, replicas(), "a preview changes nothing")
	id, err = b.core.HelmUpgrade(ctx, upgrade)
	sessionDone(t, b.ev, id, err)
	assert.EqualValues(t, 3, replicas())
	_, err = adminKube.CoreV1().Services(ns).Get(ctx, "app-web", metav1.GetOptions{})
	require.NoError(t, err)

	history, err := b.core.HelmHistory(ctx, b.id, ns, "app")
	require.NoError(t, err)
	require.Len(t, history, 2)
	assert.Equal(t, "deployed", history[0].Status)
	assert.Equal(t, "superseded", history[1].Status)

	id, err = b.core.HelmRollback(ctx, b.id, ns, "app", 1, core.ActionOptions{})
	sessionDone(t, b.ev, id, err)
	assert.EqualValues(t, 1, replicas())
	_, err = adminKube.CoreV1().Services(ns).Get(ctx, "app-web", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err), "the rollback removes the added Service: %v", err)

	releases, err := b.core.HelmReleases(ctx, b.id, "")
	require.NoError(t, err)
	var found bool
	for _, r := range releases {
		if r.Namespace == ns && r.Name == "app" {
			found = true
			assert.Equal(t, 3, r.Revision)
		}
	}
	assert.True(t, found, "all namespaces lists the release: %+v", releases)

	id, err = b.core.HelmUninstall(ctx, b.id, ns, "app", core.HelmUninstallOptions{})
	sessionDone(t, b.ev, id, err)
	_, err = deployment()
	assert.True(t, apierrors.IsNotFound(err), "uninstall removes the Deployment: %v", err)
	releases, err = b.core.HelmReleases(ctx, b.id, ns)
	require.NoError(t, err)
	assert.Empty(t, releases)
}
