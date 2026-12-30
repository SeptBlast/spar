package core

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/kube"
	kubefakehelm "helm.sh/helm/v4/pkg/kube/fake"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/helm"
	"github.com/SeptBlast/spar/internal/helm/helmtest"
)

// helmKube is a Helm kube client that changes nothing. With block set, waits
// hang until it is closed; with updateGate set, Update does. It records the
// writes that got through.
type helmKube struct {
	kubefakehelm.PrintingKubeClient
	block, updateGate chan struct{}
	// onSession, when set, runs when a session builds its configuration.
	onSession func()

	mu  sync.Mutex
	ops []string
}

func (k *helmKube) add(op string) {
	k.mu.Lock()
	k.ops = append(k.ops, op)
	k.mu.Unlock()
}

func (k *helmKube) log() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return strings.Join(k.ops, ",")
}

// gatedKube refuses what the real client's gated transport would.
type gatedKube struct {
	*helmKube
	gate func() error
}

func (k gatedKube) Update(a, b kube.ResourceList, o ...kube.ClientUpdateOption) (*kube.Result, error) {
	k.add("update-start")
	if k.updateGate != nil {
		<-k.updateGate
	}
	if err := k.gate(); err != nil {
		return &kube.Result{}, err
	}
	k.add("update")
	return k.PrintingKubeClient.Update(a, b, o...)
}

func (k gatedKube) GetWaiterWithOptions(s kube.WaitStrategy, _ ...kube.WaitOption) (kube.Waiter, error) {
	w, err := k.GetWaiter(s)
	return gatedWaiter{Waiter: w, k: k}, err
}

type gatedWaiter struct {
	kube.Waiter
	k gatedKube
}

func (w gatedWaiter) Wait(r kube.ResourceList, d time.Duration) error {
	w.k.add("wait")
	if w.k.block != nil {
		<-w.k.block
	}
	if err := w.k.gate(); err != nil {
		return err
	}
	return w.Waiter.Wait(r, d)
}

// newHelmFixture is newFixture with Helm on in-memory release storage, one
// per cluster, and the test chart in the repository "local".
func newHelmFixture(t *testing.T) (*fixture, *helmKube) {
	t.Helper()
	f := newFixture(t)
	client := &helmKube{PrintingKubeClient: kubefakehelm.PrintingKubeClient{Out: discard{}, LogOutput: discard{}}}
	var mu sync.Mutex
	drivers := map[string]*driver.Memory{}
	f.core.helmConfig = func(conn *cluster.Conn, namespace string, gate *helm.Gate) (*action.Configuration, error) {
		mu.Lock()
		defer mu.Unlock()
		d := drivers[conn.ID]
		if d == nil {
			d = driver.NewMemory()
			drivers[conn.ID] = d
		}
		d.SetNamespace(namespace)
		cfg := action.NewConfiguration()
		cfg.Releases = storage.Init(d)
		cfg.KubeClient = gatedKube{helmKube: client, gate: gate.Err}
		cfg.Capabilities = common.DefaultCapabilities.Copy()
		if client.onSession != nil && f.core.sessions.Count() > 0 {
			hook := client.onSession
			client.onSession = nil
			hook()
		}
		return cfg, nil
	}
	srv := helmtest.Repo(t, "../../test/testdata/charts/spar-test", "0.1.0", "0.2.0")
	require.NoError(t, f.core.HelmAddRepo(context.Background(), HelmRepoSpec{Name: "local", URL: srv.URL}))
	f.audit.reset()
	return f, client
}

type discard struct{}

func (discard) Write(b []byte) (int, error) { return len(b), nil }

// finished waits for a session to close and returns its error and lines.
func finished(t *testing.T, f *fixture, id string) (*apierr.Error, []string) {
	t.Helper()
	var closed event.Event
	require.Eventually(t, func() bool {
		var ok bool
		closed, ok = f.events.find(func(e event.Event) bool { return e.Type == "session-closed" && e.SessionID == id })
		return ok
	}, 10*time.Second, 5*time.Millisecond)
	var lines []string
	f.events.mu.Lock()
	defer f.events.mu.Unlock()
	for _, e := range f.events.evs {
		if e.Type == "session-data" && e.SessionID == id {
			lines = append(lines, e.Lines...)
		}
	}
	return closed.Error, lines
}

func ok(t *testing.T, f *fixture) func(id string, err error) {
	return func(id string, err error) {
		t.Helper()
		require.NoError(t, err)
		failure, lines := finished(t, f, id)
		require.Nil(t, failure)
		require.Equal(t, "done", lines[len(lines)-1])
	}
}

const testPassword = "s3cret-value"

func installReq(cluster string) HelmInstallRequest {
	return HelmInstallRequest{
		Cluster: cluster, Namespace: "team", Release: "app", Chart: "local/spar-test", Version: "0.1.0",
		Values: "replicas: 2\npassword: " + testPassword + "\n",
	}
}

func upgradeReq(cluster, values string) HelmUpgradeRequest {
	return HelmUpgradeRequest{
		Cluster: cluster, Namespace: "team", Release: "app", Chart: "local/spar-test",
		Values: values, ResetValues: true,
	}
}

// audited returns the audit log as text, for asserting what never appears.
func audited(t *testing.T, f *fixture) string {
	t.Helper()
	b, err := json.Marshal(f.audit.all())
	require.NoError(t, err)
	return string(b)
}

func TestHelmInstallReadsAndAudit(t *testing.T) {
	f, _ := newHelmFixture(t)
	ctx := context.Background()

	plan, err := f.core.HelmInstallPreview(ctx, installReq("dev"))
	require.NoError(t, err)
	assert.Equal(t, "0.1.0", plan.ChartVersion)
	assert.Zero(t, plan.Revision)
	assert.Len(t, plan.Changes, 3)
	assert.Empty(t, plan.Risks)
	assert.NotContains(t, plan.New, testPassword, "Secret values are masked")
	releases, err := f.core.HelmReleases(ctx, "dev", "")
	require.NoError(t, err)
	require.Empty(t, releases, "a preview changes nothing")
	assert.Empty(t, f.audit.all(), "a preview is not audited")

	ok(t, f)(f.core.HelmInstall(ctx, installReq("dev")))

	releases, err = f.core.HelmReleases(ctx, "dev", "")
	require.NoError(t, err)
	require.Len(t, releases, 1)
	assert.Equal(t, "deployed", releases[0].Status)
	assert.Equal(t, "spar-test", releases[0].Chart)
	assert.Equal(t, 1, releases[0].Revision)

	d, err := f.core.HelmRelease(ctx, "dev", "team", "app", 0)
	require.NoError(t, err)
	assert.Contains(t, d.Values, testPassword, "the user's own values are shown")
	assert.NotContains(t, d.Values, "image:")
	assert.Contains(t, d.ComputedValues, "image:")
	assert.Contains(t, d.Manifest, "kind: Secret")
	assert.NotContains(t, d.Manifest, testPassword)
	assert.Contains(t, d.Notes, "app is installed")

	entries := f.audit.all()
	require.Len(t, entries, 2)
	for _, e := range entries {
		assert.Equal(t, "helm-install", e.Verb)
		assert.Equal(t, "dev", e.Cluster)
		assert.Equal(t, "team", e.Namespace)
		assert.Equal(t, "app", e.Name)
		assert.Equal(t, "ok", e.Result)
	}
	assert.Equal(t, "start chart=local/spar-test version=0.1.0", entries[0].Detail)
	assert.Equal(t, "completed chart=spar-test version=0.1.0 revision=1", entries[1].Detail)
	assert.NotContains(t, audited(t, f), testPassword)
	assert.NotContains(t, audited(t, f), "ConfigMap")

	_, err = f.core.HelmInstallPreview(ctx, installReq("dev"))
	assert.Equal(t, apierr.Conflict, codeOf(t, err), "the name is taken")
}

func TestHelmFailuresAuditNoValues(t *testing.T) {
	f, _ := newHelmFixture(t)
	req := installReq("dev")
	req.Values = "fail: " + testPassword

	id, err := f.core.HelmInstall(context.Background(), req)
	require.NoError(t, err)
	failure, _ := finished(t, f, id)
	require.NotNil(t, failure)
	assert.Equal(t, apierr.Invalid, failure.Code)
	assert.Contains(t, failure.Message, testPassword, "the user sees why")

	entries := f.audit.all()
	require.Len(t, entries, 2)
	assert.Equal(t, "error", entries[1].Result)
	assert.NotContains(t, audited(t, f), testPassword)

	req.Values = "password: [" + testPassword
	_, err = f.core.HelmInstallPreview(context.Background(), req)
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	assert.NotContains(t, msgOf(t, err), testPassword)
}

func TestHelmUpgradePreviewRollbackAndUninstall(t *testing.T) {
	f, _ := newHelmFixture(t)
	ctx := context.Background()
	ok(t, f)(f.core.HelmInstall(ctx, installReq("dev")))

	up := upgradeReq("dev", "replicas: 3\nservice: {enabled: true}\n")
	plan, err := f.core.HelmUpgradePreview(ctx, up)
	require.NoError(t, err)
	assert.Equal(t, "0.2.0", plan.ChartVersion)
	assert.Equal(t, 1, plan.Revision)
	changes := map[string]string{}
	for _, c := range plan.Changes {
		changes[c.Kind] = c.Change
	}
	assert.Equal(t, map[string]string{"Deployment": "changed", "Service": "added", "Secret": "removed"}, changes)
	assert.Equal(t, []string{"Secret team/app-secret is deleted"}, plan.Risks)

	f.audit.reset()
	ok(t, f)(f.core.HelmUpgrade(ctx, up))
	entries := f.audit.all()
	require.Len(t, entries, 2)
	assert.Equal(t, "helm-upgrade", entries[1].Verb)
	assert.Equal(t, "completed chart=spar-test version=0.2.0 revision=2", entries[1].Detail)

	d, err := f.core.HelmDiffRevisions(ctx, "dev", "team", "app", 1, 2)
	require.NoError(t, err)
	assert.Contains(t, d.FromValues, "replicas: 2")
	assert.Contains(t, d.ToValues, "replicas: 3")
	assert.Contains(t, d.FromManifest, "replicas: 2")
	assert.Contains(t, d.ToManifest, "replicas: 3")
	assert.NotContains(t, d.FromManifest, testPassword)

	f.audit.reset()
	ok(t, f)(f.core.HelmRollback(ctx, "dev", "team", "app", 1, ActionOptions{}))
	entries = f.audit.all()
	require.Len(t, entries, 2)
	assert.Equal(t, "helm-rollback", entries[0].Verb)
	assert.Equal(t, "completed chart=spar-test version=0.1.0 revision=3 rolledBackTo=1", entries[1].Detail)
	history, err := f.core.HelmHistory(ctx, "dev", "team", "app")
	require.NoError(t, err)
	require.Len(t, history, 3)
	assert.Equal(t, 3, history[0].Revision)
	assert.Equal(t, "0.1.0", history[0].ChartVersion)
	rolled, err := f.core.HelmRelease(ctx, "dev", "team", "app", 0)
	require.NoError(t, err)
	assert.Contains(t, rolled.Values, "replicas: 2")

	_, err = f.core.HelmRollback(ctx, "dev", "team", "app", 9, ActionOptions{})
	assert.Equal(t, apierr.NotFound, codeOf(t, err))

	ok(t, f)(f.core.HelmUninstall(ctx, "dev", "team", "app", HelmUninstallOptions{KeepHistory: true}))
	releases, err := f.core.HelmReleases(ctx, "dev", "")
	require.NoError(t, err)
	require.Len(t, releases, 1)
	assert.Equal(t, "uninstalled", releases[0].Status)

	ok(t, f)(f.core.HelmUninstall(ctx, "dev", "team", "app", HelmUninstallOptions{}))
	releases, err = f.core.HelmReleases(ctx, "dev", "")
	require.NoError(t, err)
	assert.Empty(t, releases)
	_, err = f.core.HelmHistory(ctx, "dev", "team", "app")
	assert.Equal(t, apierr.NotFound, codeOf(t, err))
}

func TestHelmReadOnlyRefusesMutationsOnly(t *testing.T) {
	f, _ := newHelmFixture(t)
	ctx := context.Background()

	for verb, call := range map[string]func() (string, error){
		"helm-install": func() (string, error) { return f.core.HelmInstall(ctx, installReq("ro")) },
		"helm-upgrade": func() (string, error) { return f.core.HelmUpgrade(ctx, upgradeReq("ro", "")) },
		"helm-rollback": func() (string, error) {
			return f.core.HelmRollback(ctx, "ro", "team", "app", 1, ActionOptions{Confirm: "app"})
		},
		"helm-uninstall": func() (string, error) {
			return f.core.HelmUninstall(ctx, "ro", "team", "app", HelmUninstallOptions{Confirm: "app"})
		},
	} {
		f.audit.reset()
		_, err := call()
		assert.Equal(t, apierr.Forbidden, codeOf(t, err), verb)
		entries := f.audit.all()
		require.Len(t, entries, 1, verb)
		assert.Equal(t, verb, entries[0].Verb)
		assert.Equal(t, "error", entries[0].Result)
	}
	assert.Zero(t, f.core.sessions.Count())

	_, err := f.core.HelmInstallPreview(ctx, installReq("ro"))
	require.NoError(t, err)
	_, err = f.core.HelmReleases(ctx, "ro", "")
	require.NoError(t, err)
}

func TestHelmProductionConfirmation(t *testing.T) {
	f, _ := newHelmFixture(t)
	ctx := context.Background()
	// An install with no risks needs no confirmation.
	ok(t, f)(f.core.HelmInstall(ctx, installReq("prod")))
	ok(t, f)(f.core.HelmUpgrade(ctx, upgradeReq("prod", "replicas: 3\npassword: other\n")))

	for name, values := range map[string]string{
		"deletion":      "replicas: 3\n",
		"scale to zero": "replicas: 0\npassword: other\n",
	} {
		req := upgradeReq("prod", values)
		_, err := f.core.HelmUpgrade(ctx, req)
		assert.Equal(t, apierr.Invalid, codeOf(t, err), name)
		assert.Equal(t, confirmNameMessage, msgOf(t, err), name)
		req.Confirm = "ap"
		_, err = f.core.HelmUpgrade(ctx, req)
		assert.Equal(t, confirmNameMessage, msgOf(t, err), name)
	}
	zero := installReq("prod")
	zero.Release, zero.Values = "zero", "replicas: 0"
	_, err := f.core.HelmInstall(ctx, zero)
	assert.Equal(t, confirmNameMessage, msgOf(t, err))

	_, err = f.core.HelmRollback(ctx, "prod", "team", "app", 1, ActionOptions{})
	assert.Equal(t, confirmNameMessage, msgOf(t, err))
	_, err = f.core.HelmUninstall(ctx, "prod", "team", "app", HelmUninstallOptions{})
	assert.Equal(t, confirmNameMessage, msgOf(t, err))
	history, err := f.core.HelmHistory(ctx, "prod", "team", "app")
	require.NoError(t, err)
	require.Len(t, history, 2, "nothing was changed")

	risky := upgradeReq("prod", "replicas: 0\n")
	risky.Confirm = "app"
	ok(t, f)(f.core.HelmUpgrade(ctx, risky))
	ok(t, f)(f.core.HelmRollback(ctx, "prod", "team", "app", 1, ActionOptions{Confirm: "app"}))
	ok(t, f)(f.core.HelmUninstall(ctx, "prod", "team", "app", HelmUninstallOptions{Confirm: "app"}))
}

func TestHelmNeverDials(t *testing.T) {
	f := newFixtureWith(t, false)
	ctx := context.Background()
	calls := []func() error{
		func() error { _, err := f.core.HelmReleases(ctx, "dev", ""); return err },
		func() error { _, err := f.core.HelmRelease(ctx, "dev", "n", "r", 0); return err },
		func() error { _, err := f.core.HelmHistory(ctx, "dev", "n", "r"); return err },
		func() error { _, err := f.core.HelmDiffRevisions(ctx, "dev", "n", "r", 1, 2); return err },
		func() error { _, err := f.core.HelmUpgradePreview(ctx, upgradeReq("dev", "")); return err },
		func() error { _, err := f.core.HelmInstallPreview(ctx, installReq("dev")); return err },
		func() error { _, err := f.core.HelmInstall(ctx, installReq("dev")); return err },
		func() error { _, err := f.core.HelmUpgrade(ctx, upgradeReq("dev", "")); return err },
		func() error { _, err := f.core.HelmRollback(ctx, "dev", "n", "r", 1, ActionOptions{}); return err },
		func() error { _, err := f.core.HelmUninstall(ctx, "dev", "n", "r", HelmUninstallOptions{}); return err },
	}
	for i, call := range calls {
		assert.Equal(t, apierr.Unreachable, codeOf(t, call()), i)
	}
	assert.Zero(t, f.dials.Load())
}
