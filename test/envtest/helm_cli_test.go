//go:build envtest

package envtest

// Releases shared with the Helm CLI. Its actions are played by the SDK with
// the field manager the CLI sets.

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v4/pkg/action"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	"helm.sh/helm/v4/pkg/kube"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/SeptBlast/spar/internal/core"
	"github.com/SeptBlast/spar/internal/helm"
)

// asCLI runs f with a configuration and field manager as `helm` has them.
func (r *stopRig) asCLI(f func(cfg *action.Configuration, c *chart.Chart)) {
	r.t.Helper()
	cfg, err := helm.NewConfiguration(adminCfg, adminKube, r.ns, helm.NewGate(func() error { return nil }))
	require.NoError(r.t, err)
	c, err := loader.LoadDir("../testdata/charts/spar-test")
	require.NoError(r.t, err)
	previous := kube.ManagedFieldsManager
	kube.ManagedFieldsManager = "helm"
	defer func() { kube.ManagedFieldsManager = previous }()
	f(cfg, c)
}

func TestEnvtestHelmUpgradesACLIInstalledRelease(t *testing.T) {
	r := newStopRig(t)
	r.asCLI(func(cfg *action.Configuration, c *chart.Chart) {
		in := action.NewInstall(cfg)
		in.ReleaseName, in.Namespace, in.WaitStrategy = "app", r.ns, kube.HookOnlyStrategy
		_, err := in.RunWithContext(context.Background(), c, map[string]any{})
		require.NoError(t, err)
	})
	id, err := r.upgrade("replicas: 2\nmessage: x\n", false)
	sessionDone(t, r.ev, id, err)
}

func TestEnvtestHelmCLIUpgradesASparRelease(t *testing.T) {
	r := newStopRig(t)
	r.install("")
	r.asCLI(func(cfg *action.Configuration, c *chart.Chart) {
		up := action.NewUpgrade(cfg)
		up.Namespace, up.WaitStrategy, up.ResetValues = r.ns, kube.HookOnlyStrategy, true
		_, err := up.RunWithContext(context.Background(), "app", c, map[string]any{"replicas": 3, "message": "x"})
		require.NoError(t, err)
	})
}

// Another client rolls back to the same revision while Spar's rollback waits
// for its hook: stopping Spar's must leave theirs alone.
func TestEnvtestHelmStopLeavesAConcurrentRollbackAlone(t *testing.T) {
	ctx := context.Background()
	r := newStopRig(t)
	const values = "rollbackHook: true\nrollbackHookPolicy: hook-failed\n"
	r.install(values)
	id, err := r.upgrade(values+"replicas: 2\n", false)
	sessionDone(t, r.ev, id, err)
	id, err = r.core.HelmRollback(ctx, r.id, r.ns, "app", 1, core.ActionOptions{})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		jobs, err := adminKube.BatchV1().Jobs(r.ns).List(ctx, metav1.ListOptions{})
		return err == nil && len(jobs.Items) > 0
	}, 30*time.Second, 20*time.Millisecond)
	r.asCLI(func(cfg *action.Configuration, _ *chart.Chart) {
		rb := action.NewRollback(cfg)
		rb.Version, rb.DisableHooks, rb.WaitStrategy = 1, true, kube.HookOnlyStrategy
		require.NoError(t, rb.Run("app"))
	})
	require.NoError(t, r.core.CloseSession(ctx, id))
	r.closed(id)

	assert.Equal(t, []string{"superseded", "superseded", "failed", "deployed"}, r.statuses())
}

func TestEnvtestHelmStopDuringPreDeleteHook(t *testing.T) {
	r := newStopRig(t)
	r.install("deleteHook: true\n")
	r.stopAt(func() (string, error) {
		return r.core.HelmUninstall(context.Background(), r.id, r.ns, "app", core.HelmUninstallOptions{})
	}, sends("/jobs/", http.MethodPost, http.MethodPatch))

	assert.Equal(t, []string{"failed"}, r.statuses())
	// Still a release that can be upgraded.
	id, err := r.upgrade("replicas: 2", false)
	sessionDone(t, r.ev, id, err)
}
