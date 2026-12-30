//go:build envtest

package envtest

// Releases shared with the Helm CLI. Its actions are played by the SDK with
// the field manager the CLI sets.

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v4/pkg/action"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	"helm.sh/helm/v4/pkg/kube"
	ri "helm.sh/helm/v4/pkg/release"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage/driver"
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

// onUpdate runs hook before the first release write that at matches.
type onUpdate struct {
	driver.Driver
	at   func(*release.Release) bool
	hook *func()
}

func (d onUpdate) Update(key string, rel ri.Releaser) error {
	if h := *d.hook; h != nil && d.at(rel.(*release.Release)) {
		*d.hook = nil
		h()
	}
	return d.Driver.Update(key, rel)
}

// onCreate runs hook before the first release creation.
type onCreate struct {
	driver.Driver
	hook *func()
}

func (d onCreate) Create(key string, rel ri.Releaser) error {
	if h := *d.hook; h != nil {
		*d.hook = nil
		h()
	}
	return d.Driver.Create(key, rel)
}

// cliUpgrade is `helm upgrade`, with driver writes going through wrap.
func (r *stopRig) cliUpgrade(replicas int, wrap func(driver.Driver) driver.Driver, labels map[string]string) (err error) {
	r.t.Helper()
	r.asCLI(func(cfg *action.Configuration, c *chart.Chart) {
		if wrap != nil {
			cfg.Releases.Driver = wrap(cfg.Releases.Driver)
		}
		up := action.NewUpgrade(cfg)
		up.Namespace, up.WaitStrategy, up.ResetValues, up.Labels = r.ns, kube.HookOnlyStrategy, true, labels
		_, err = up.RunWithContext(context.Background(), "app", c, map[string]any{"replicas": replicas})
	})
	return err
}

// refusedUpgrade leaves a release as a refused upgrade of Spar does before it
// is recorded: revision 2 deployed, though not every request was sent.
func (r *stopRig) refusedUpgrade() helm.Snapshot {
	r.t.Helper()
	r.install("")
	var before helm.Snapshot
	r.asCLI(func(cfg *action.Configuration, _ *chart.Chart) {
		var err error
		before, err = helm.Before(cfg, "app")
		require.NoError(r.t, err)
	})
	require.NoError(r.t, r.cliUpgrade(2, nil, map[string]string{"spar.dev/action": "abc"}))
	return before
}

func (r *stopRig) abandon(before helm.Snapshot, wrap func(driver.Driver) driver.Driver) {
	r.t.Helper()
	r.asCLI(func(cfg *action.Configuration, _ *chart.Chart) {
		if wrap != nil {
			cfg.Releases.Driver = wrap(cfg.Releases.Driver)
		}
		_, err := helm.Abandon(cfg, "app", before, helm.Own{Action: "abc"}, true, "stopped")
		require.NoError(r.t, err)
	})
}

// A CLI upgrade that read the history while Spar's refused revision was still
// deployed, and creates its own only after Spar restored the replaced one,
// must not leave both deployed.
func TestEnvtestHelmCLIUpgradeStraddlingTheRestore(t *testing.T) {
	r := newStopRig(t)
	before := r.refusedUpgrade()
	restore := func() { r.abandon(before, nil) }

	err := r.cliUpgrade(3, func(d driver.Driver) driver.Driver { return onCreate{d, &restore} }, nil)

	require.Nil(t, restore, "Spar restored while the CLI was upgrading")
	assert.ErrorContains(t, err, "already exists")
	assert.Equal(t, []string{"superseded", "deployed", "failed"}, r.statuses())
	require.NoError(t, r.cliUpgrade(3, nil, nil), "the release is not left pending")
	assert.Equal(t, []string{"superseded", "superseded", "failed", "deployed"}, r.statuses())
}

// A CLI upgrade that starts while Spar records a refused one is turned away.
func TestEnvtestHelmCLIUpgradeDuringAbandonIsRefused(t *testing.T) {
	for name, at := range map[string]func(*release.Release) bool{
		"before the first write": func(*release.Release) bool { return true },
		"before the restore":     func(r *release.Release) bool { return r.Info.Status == rcommon.StatusDeployed },
	} {
		t.Run(name, func(t *testing.T) {
			r := newStopRig(t)
			before := r.refusedUpgrade()
			var err error
			hook := func() { err = r.cliUpgrade(3, nil, nil) }
			r.abandon(before, func(d driver.Driver) driver.Driver { return onUpdate{d, at, &hook} })
			require.Nil(t, hook, "the CLI tried meanwhile")

			assert.ErrorContains(t, err, "another operation")
			assert.Equal(t, []string{"superseded", "deployed", "failed"}, r.statuses())
		})
	}
}

// A CLI upgrade that completes before Spar's placeholder owns the release:
// nothing is restored.
func TestEnvtestHelmCLIUpgradeBeforeThePlaceholder(t *testing.T) {
	r := newStopRig(t)
	before := r.refusedUpgrade()
	var err error
	hook := func() { err = r.cliUpgrade(3, nil, nil) }
	r.abandon(before, func(d driver.Driver) driver.Driver { return onCreate{d, &hook} })

	require.Nil(t, hook, "the CLI upgraded meanwhile")
	require.NoError(t, err)
	assert.Equal(t, []string{"superseded", "failed", "deployed"}, r.statuses())
}

// firstUninstallingWrite reports whether r stores a release as uninstalling.
func firstUninstallingWrite(t *testing.T, r *http.Request) bool {
	if r.Method != http.MethodPut || !strings.Contains(r.URL.Path, "/secrets/sh.helm.release.v1.") {
		return false
	}
	body, err := r.GetBody()
	if !assert.NoError(t, err) {
		return false
	}
	b, err := io.ReadAll(body)
	assert.NoError(t, err)
	return bytes.Contains(b, []byte("uninstalling"))
}

// The automatic uninstall of a failed install has read the history and is
// about to store its first write when the CLI upgrades.
func TestEnvtestHelmCLIUpgradeDuringAutomaticUninstall(t *testing.T) {
	ctx := context.Background()
	r := newStopRig(t)
	var upgradeErr error
	var raced atomic.Bool
	r.trips.mu.Lock()
	r.trips.before = func(req *http.Request) {
		if firstUninstallingWrite(t, req) && raced.CompareAndSwap(false, true) {
			upgradeErr = r.cliUpgrade(2, nil, nil)
		}
	}
	r.trips.mu.Unlock()
	// The Stop fails the install.
	failure := r.stopAt(func() (string, error) {
		return r.core.HelmInstall(ctx, core.HelmInstallRequest{
			Cluster: r.id, Namespace: r.ns, Release: "app", Chart: "local/spar-test", RollbackOnFailure: true,
		})
	}, sends("/deployments", http.MethodPost, http.MethodPatch))

	require.True(t, raced.Load(), "the CLI upgraded at the write")
	assert.ErrorContains(t, upgradeErr, "another operation")
	assert.Contains(t, failure, "the failed release was uninstalled")
	_, err := r.core.HelmHistory(ctx, r.id, r.ns, "app")
	assert.ErrorContains(t, err, "not found", "no revision is left of the release")
}

// defaultRollback is `helm rollback app`: Helm targets the latest revision
// minus one.
func (r *stopRig) defaultRollback() {
	r.t.Helper()
	r.asCLI(func(cfg *action.Configuration, _ *chart.Chart) {
		rb := action.NewRollback(cfg)
		rb.WaitStrategy = kube.HookOnlyStrategy
		require.NoError(r.t, rb.Run("app"))
	})
}

// After a stopped action of Spar, the CLI's rollback without a revision goes
// to what was deployed before it, not to the refused release.
func TestEnvtestHelmCLIDefaultRollbackAfterAStoppedUpgrade(t *testing.T) {
	r := newStopRig(t)
	r.install(withExtras)
	r.stopAt(func() (string, error) { return r.upgrade("replicas: 2\n", false) }, deletes)
	require.Equal(t, []string{"superseded", "deployed", "failed"}, r.statuses())

	r.defaultRollback()

	d, err := r.core.HelmRelease(context.Background(), r.id, r.ns, "app", 0)
	require.NoError(t, err)
	assert.Equal(t, "Rollback to 2", d.Description)
	assert.Contains(t, d.Values, "password: x", "revision 1's values")
	dep, err := adminKube.AppsV1().Deployments(r.ns).Get(context.Background(), "app-web", metav1.GetOptions{})
	require.NoError(t, err)
	assert.EqualValues(t, 1, *dep.Spec.Replicas)
	require.NoError(t, r.service())
	require.NoError(t, r.secret())
}

// A failure between taking the placeholder and running the automatic uninstall
// must not leave the release pending.
func TestEnvtestHelmPlaceholderIsNotLeftPending(t *testing.T) {
	for name, tc := range map[string]struct {
		lost bool
		// fails matches the request to fail, given whether the placeholder has
		// been sent.
		fails func(req *http.Request, reserved *bool) bool
	}{
		"the history read after Reserve fails": {fails: func(req *http.Request, reserved *bool) bool {
			if isPlaceholderCreate(req) {
				*reserved = true
				return false
			}
			return *reserved && req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/secrets")
		}},
		"the answer to the placeholder is lost": {lost: true, fails: func(req *http.Request, _ *bool) bool {
			return isPlaceholderCreate(req)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			r := newStopRig(t)
			var reserved, done bool
			var mu sync.Mutex
			r.trips.mu.Lock()
			r.trips.lost = tc.lost
			r.trips.fail = func(req *http.Request) bool {
				mu.Lock()
				defer mu.Unlock()
				if done || !tc.fails(req, &reserved) {
					return false
				}
				done = true
				return true
			}
			r.trips.mu.Unlock()
			failure := r.stopAt(func() (string, error) {
				return r.core.HelmInstall(ctx, core.HelmInstallRequest{
					Cluster: r.id, Namespace: r.ns, Release: "app", Chart: "local/spar-test", RollbackOnFailure: true,
				})
			}, sends("/deployments", http.MethodPost, http.MethodPatch))

			mu.Lock()
			require.True(t, done, "the failure was injected")
			mu.Unlock()
			assert.Contains(t, failure, "undoing it failed")
			assert.Equal(t, []string{"failed", "failed"}, r.statuses())
			require.NoError(t, r.cliUpgrade(2, nil, nil), "the release can be upgraded")
		})
	}
}

// isPlaceholderCreate matches the POST of revision 2 of a failed install.
func isPlaceholderCreate(req *http.Request) bool {
	if req.Method != http.MethodPost || !strings.HasSuffix(req.URL.Path, "/secrets") {
		return false
	}
	body, err := req.GetBody()
	if err != nil {
		return false
	}
	b, err := io.ReadAll(body)
	return err == nil && bytes.Contains(b, []byte("sh.helm.release.v1.app.v2"))
}
