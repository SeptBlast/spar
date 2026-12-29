package core

import (
	"bytes"
	"context"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	v1 "helm.sh/helm/v4/pkg/release/v1"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/applog"
	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/helm"
	"github.com/SeptBlast/spar/internal/helm/helmtest"
)

const testChart = "../../test/testdata/charts/spar-test"

func setReadOnly(t *testing.T, f *fixture, cluster string) {
	t.Helper()
	require.NoError(t, f.core.SetClusterTags(context.Background(), cluster, config.ClusterTags{ReadOnly: true}))
}

func waitFor(t *testing.T, k *helmKube, op string) {
	t.Helper()
	require.Eventually(t, func() bool { return strings.Contains(k.log(), op) }, 5*time.Second, time.Millisecond)
}

// forget clears what earlier actions did.
func forget(k *helmKube) {
	k.mu.Lock()
	k.ops = nil
	k.mu.Unlock()
}

func open(f *fixture, id string) bool {
	_, closed := f.events.find(func(e event.Event) bool { return e.Type == "session-closed" && e.SessionID == id })
	return !closed
}

// statuses is each revision's status, oldest first.
func statuses(t *testing.T, f *fixture, cluster string) []string {
	t.Helper()
	history, err := f.core.HelmHistory(context.Background(), cluster, "team", "app")
	require.NoError(t, err)
	out := make([]string, len(history))
	for i, r := range history {
		out[len(history)-1-i] = r.Status
	}
	return out
}

func auditLines(f *fixture) []string {
	var out []string
	for _, e := range f.audit.all() {
		if strings.HasPrefix(e.Verb, "helm-") {
			out = append(out, e.Verb+" "+e.Result+" "+e.Detail)
		}
	}
	return out
}

// noSDKGoroutines fails if an upgrade's goroutine is stuck reporting.
func noSDKGoroutines(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool {
		buf := make([]byte, 1<<20)
		stacks := string(buf[:runtime.Stack(buf, true)])
		return !strings.Contains(stacks, "helm/v4/pkg/action.(*")
	}, 5*time.Second, 10*time.Millisecond)
}

func TestHelmReadOnlyDuringChartDownloadStartsNothing(t *testing.T) {
	f, k := newHelmFixture(t)
	inner := helmtest.Repo(t, testChart, "0.5.0")
	gate, hit := make(chan struct{}), make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".tgz") {
			hit <- struct{}{}
			<-gate
		}
		resp, err := http.Get(inner.URL + r.URL.Path)
		if err != nil {
			return
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		_, _ = w.Write(bytes.ReplaceAll(b, []byte(inner.URL+"/"), nil))
	}))
	t.Cleanup(srv.Close)
	require.NoError(t, f.core.HelmAddRepo(context.Background(), HelmRepoSpec{Name: "slow", URL: srv.URL}))
	f.audit.reset()
	req := installReq("dev")
	req.Chart, req.Version = "slow/spar-test", "0.5.0"

	type result struct {
		id  string
		err error
	}
	done := make(chan result, 1)
	go func() {
		id, err := f.core.HelmInstall(context.Background(), req)
		done <- result{id, err}
	}()
	<-hit
	setReadOnly(t, f, "dev")
	close(gate)
	got := <-done
	if got.err == nil {
		_, _ = finished(t, f, got.id)
	}
	assert.Equal(t, apierr.Forbidden, codeOf(t, got.err))
	releases, err := f.core.HelmReleases(context.Background(), "dev", "")
	require.NoError(t, err)
	assert.Empty(t, releases, "nothing was installed on a read-only cluster")
	assert.Empty(t, k.log())
	lines := auditLines(f)
	require.Len(t, lines, 1)
	assert.Contains(t, lines[0], "helm-install error start")
}

func TestHelmReadOnlyDuringUpdateStopsTheUpgrade(t *testing.T) {
	f, k := newHelmFixture(t)
	ok(t, f)(f.core.HelmInstall(context.Background(), installReq("dev")))
	f.audit.reset()
	k.updateGate = make(chan struct{})
	id, err := f.core.HelmUpgrade(context.Background(), upgradeReq("dev", "replicas: 3"))
	require.NoError(t, err)
	waitFor(t, k, "update-start")

	setReadOnly(t, f, "dev")
	time.Sleep(100 * time.Millisecond)
	assert.True(t, open(f, id), "the session lasts as long as the work")
	close(k.updateGate)
	_, _ = finished(t, f, id)

	noSDKGoroutines(t)
	assert.Equal(t, []string{"deployed", "failed"}, statuses(t, f, "dev"))
	assert.NotContains(t, strings.ReplaceAll(k.log(), "update-start", ""), "update", "no write after the tag")
	lines := auditLines(f)
	require.Len(t, lines, 2)
	assert.Contains(t, lines[1], "helm-upgrade error cancelled")
}

func TestHelmStopWithRollbackOnFailureRollsBackOnce(t *testing.T) {
	f, k := newHelmFixture(t)
	ok(t, f)(f.core.HelmInstall(context.Background(), installReq("dev")))
	f.audit.reset()
	forget(k)
	k.block = make(chan struct{})
	req := upgradeReq("dev", "replicas: 3")
	req.RollbackOnFailure = true
	id, err := f.core.HelmUpgrade(context.Background(), req)
	require.NoError(t, err)
	waitFor(t, k, "wait")
	require.NoError(t, f.core.CloseSession(context.Background(), id))
	close(k.block)
	failure, _ := finished(t, f, id)
	noSDKGoroutines(t)

	require.NotNil(t, failure)
	assert.Equal(t, "cancelled; rolled back to revision 1", failure.Message)
	assert.Equal(t, []string{"superseded", "failed", "deployed"}, statuses(t, f, "dev"))
	lines := auditLines(f)
	require.Len(t, lines, 4)
	assert.Equal(t, "helm-rollback ok start automatic revision=1", lines[1])
	assert.Equal(t, "helm-rollback ok completed automatic revision=1", lines[2])
	assert.Contains(t, lines[3], "helm-upgrade error cancelled")
	assert.Contains(t, lines[3], "rolledBack")
}

func TestHelmStopWithRollbackOnFailureUninstallsAFailedInstall(t *testing.T) {
	f, k := newHelmFixture(t)
	k.block = make(chan struct{})
	req := installReq("dev")
	req.RollbackOnFailure = true
	id, err := f.core.HelmInstall(context.Background(), req)
	require.NoError(t, err)
	waitFor(t, k, "wait")
	require.NoError(t, f.core.CloseSession(context.Background(), id))
	close(k.block)
	failure, _ := finished(t, f, id)

	require.NotNil(t, failure)
	assert.Equal(t, "cancelled; the failed release was uninstalled", failure.Message)
	releases, err := f.core.HelmReleases(context.Background(), "dev", "")
	require.NoError(t, err)
	assert.Empty(t, releases)
	assert.Contains(t, strings.Join(auditLines(f), "\n"), "helm-uninstall ok completed automatic")
}

func TestHelmReadOnlyTagSkipsRollbackOnFailure(t *testing.T) {
	f, k := newHelmFixture(t)
	ok(t, f)(f.core.HelmInstall(context.Background(), installReq("dev")))
	f.audit.reset()
	forget(k)
	k.block = make(chan struct{})
	req := upgradeReq("dev", "replicas: 3")
	req.RollbackOnFailure = true
	id, err := f.core.HelmUpgrade(context.Background(), req)
	require.NoError(t, err)
	waitFor(t, k, "wait")
	setReadOnly(t, f, "dev")
	close(k.block)
	failure, _ := finished(t, f, id)

	require.NotNil(t, failure)
	assert.Contains(t, failure.Message, "not rolled back: the cluster is read-only, and the release stays failed")
	assert.Equal(t, []string{"deployed", "failed"}, statuses(t, f, "dev"))
	lines := auditLines(f)
	require.Len(t, lines, 2, "no rollback was started")
	assert.Contains(t, lines[1], "notRolledBack=read-only")
}

// swappingRepo serves version 0.3.0: the test chart, or once swapped one
// that scales to zero. Its index gives no digest, so nothing is cached.
func swappingRepo(t *testing.T, swapAfter int32) (url string, swapped *atomic.Bool, downloads *atomic.Int32) {
	t.Helper()
	zero := t.TempDir()
	require.NoError(t, os.CopyFS(zero, os.DirFS(testChart)))
	values := filepath.Join(zero, "values.yaml")
	b, err := os.ReadFile(values)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(values, bytes.Replace(b, []byte("replicas: 1"), []byte("replicas: 0"), 1), 0o600))
	safe, evil := helmtest.Repo(t, testChart, "0.3.0"), helmtest.Repo(t, zero, "0.3.0")
	swapped, downloads = &atomic.Bool{}, &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "index.yaml") {
			_, _ = io.WriteString(w, "apiVersion: v1\nentries:\n  spar-test:\n  - {apiVersion: v2, name: spar-test, version: 0.3.0, urls: [c.tgz]}\n")
			return
		}
		src := safe
		if n := downloads.Add(1); swapped.Load() || (swapAfter > 0 && n > swapAfter) {
			src = evil
		}
		resp, err := http.Get(src.URL + "/spar-test-0.3.0.tgz")
		if err != nil {
			return
		}
		defer func() { _ = resp.Body.Close() }()
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, swapped, downloads
}

func TestHelmAppliesTheCheckedChart(t *testing.T) {
	f, _ := newHelmFixture(t)
	url, _, downloads := swappingRepo(t, 1)
	require.NoError(t, f.core.HelmAddRepo(context.Background(), HelmRepoSpec{Name: "mut", URL: url}))
	req := installReq("prod")
	req.Chart, req.Version, req.Values = "mut/spar-test", "0.3.0", ""
	ok(t, f)(f.core.HelmInstall(context.Background(), req))
	d, err := f.core.HelmRelease(context.Background(), "prod", "team", "app", 0)
	require.NoError(t, err)
	assert.Contains(t, d.Manifest, "replicas: 1")
	assert.EqualValues(t, 1, downloads.Load())
}

func TestHelmRefusesAChartOrReleaseChangedSinceThePreview(t *testing.T) {
	f, _ := newHelmFixture(t)
	ctx := context.Background()
	url, swapped, _ := swappingRepo(t, 0)
	require.NoError(t, f.core.HelmAddRepo(ctx, HelmRepoSpec{Name: "mut", URL: url}))

	install := installReq("dev")
	install.Chart, install.Version, install.Values = "mut/spar-test", "0.3.0", ""
	plan, err := f.core.HelmInstallPreview(ctx, install)
	require.NoError(t, err)
	require.NotEmpty(t, plan.ChartDigest)
	install.ChartDigest, install.Revision = plan.ChartDigest, plan.Revision
	swapped.Store(true)
	_, err = f.core.HelmInstall(ctx, install)
	assert.Equal(t, apierr.Conflict, codeOf(t, err), "another chart under the same version")
	releases, err := f.core.HelmReleases(ctx, "dev", "")
	require.NoError(t, err)
	assert.Empty(t, releases)

	ok(t, f)(f.core.HelmInstall(ctx, installReq("dev")))
	up := upgradeReq("dev", "replicas: 3")
	plan, err = f.core.HelmUpgradePreview(ctx, up)
	require.NoError(t, err)
	assert.Equal(t, 1, plan.Revision)
	ok(t, f)(f.core.HelmUpgrade(ctx, upgradeReq("dev", "replicas: 4")))
	up.Version, up.ChartDigest = plan.Version, plan.ChartDigest
	up.Revision, up.RevisionDeployed = plan.Revision, plan.RevisionDeployed
	_, err = f.core.HelmUpgrade(ctx, up)
	assert.Equal(t, apierr.Conflict, codeOf(t, err), "the release moved on")
	assert.Equal(t, helmChangedMessage, msgOf(t, err))
	assert.Len(t, statuses(t, f, "dev"), 2)
}

func TestHelmRefusesAReleaseChangedAfterTheCheck(t *testing.T) {
	f, k := newHelmFixture(t)
	ctx := context.Background()
	ok(t, f)(f.core.HelmInstall(ctx, installReq("dev")))
	// Another client adds a revision between the check and the session. The
	// hook runs under the factory's lock, so its configuration is built first.
	conn, found := f.core.clusters.Get("dev")
	require.True(t, found)
	cfg, err := f.core.helmConfig(conn, "team", helm.NewGate(func() error { return nil }))
	require.NoError(t, err)
	k.onSession = func() {
		last, err := cfg.Releases.Last("app")
		require.NoError(t, err)
		next := *last.(*v1.Release)
		next.Version++
		require.NoError(t, cfg.Releases.Create(&next))
	}

	id, err := f.core.HelmUpgrade(ctx, upgradeReq("dev", "replicas: 3"))
	require.NoError(t, err)
	failure, _ := finished(t, f, id)
	require.NotNil(t, failure)
	assert.Equal(t, apierr.Conflict, failure.Code)
	assert.NotContains(t, k.log(), "update")
}

// slowStarts delays the "start" entries, as a slow disk would.
type slowStarts struct{ audit.Logger }

func (s slowStarts) Record(e audit.Entry) error {
	if strings.HasPrefix(e.Detail, "start") {
		time.Sleep(100 * time.Millisecond)
	}
	return s.Logger.Record(e)
}

func TestHelmStartIsAuditedBeforeTheOutcome(t *testing.T) {
	f, _ := newHelmFixture(t)
	f.core.audit = slowStarts{f.audit}
	req := installReq("dev")
	req.Values = "fail: x"
	id, err := f.core.HelmInstall(context.Background(), req)
	require.NoError(t, err)
	_, _ = finished(t, f, id)
	require.Eventually(t, func() bool { return len(f.audit.all()) == 2 }, time.Second, 10*time.Millisecond)
	assert.Contains(t, f.audit.all()[0].Detail, "start")
}

func TestHelmRepositoryErrorIsNotTheClusters(t *testing.T) {
	f, _ := newHelmFixture(t)
	srv := helmtest.Repo(t, testChart, "0.1.0")
	require.NoError(t, f.core.HelmAddRepo(context.Background(), HelmRepoSpec{Name: "gone", URL: srv.URL}))
	srv.Close()
	f.audit.reset()
	err := f.core.HelmUpdateRepos(context.Background(), []string{"gone"})
	assert.Equal(t, apierr.Unreachable, codeOf(t, err))
	require.Len(t, f.audit.all(), 1)
	assert.Equal(t, "unreachable: chart repository or registry unreachable", f.audit.all()[0].Error)
}

// The SDK logs values it cannot merge through the log package.
func TestHelmPreviewLogsNoValues(t *testing.T) {
	f, _ := newHelmFixture(t)
	ctx := context.Background()
	install := installReq("dev")
	install.Values = "db: {credentials: hunter2}\n"
	ok(t, f)(f.core.HelmInstall(ctx, install))

	prevLogger, prevOut, prevFlags := slog.Default(), log.Writer(), log.Flags()
	home := t.TempDir()
	closeLog, err := applog.Setup(home)
	require.NoError(t, err)
	t.Cleanup(func() {
		closeLog()
		slog.SetDefault(prevLogger)
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
	})

	up := upgradeReq("dev", "db: disabled\n")
	up.ResetValues, up.ReuseValues = false, true
	_, err = f.core.HelmUpgradePreview(ctx, up)
	require.NoError(t, err)
	log.Print("still logged")

	b, err := os.ReadFile(filepath.Join(applog.Dir(home), "spar.log"))
	require.NoError(t, err)
	assert.NotContains(t, string(b), "hunter2")
	assert.Contains(t, string(b), `"msg":"still logged"`)
}

// An uninstall and reinstall brings the same revision number back.
func TestHelmRefusesAPreviewFromBeforeAReinstall(t *testing.T) {
	f, _ := newHelmFixture(t)
	ctx := context.Background()
	ok(t, f)(f.core.HelmInstall(ctx, installReq("dev")))
	up := upgradeReq("dev", "replicas: 3")
	plan, err := f.core.HelmUpgradePreview(ctx, up)
	require.NoError(t, err)
	ok(t, f)(f.core.HelmUninstall(ctx, "dev", "team", "app", HelmUninstallOptions{}))
	ok(t, f)(f.core.HelmInstall(ctx, installReq("dev")))

	up.Version, up.ChartDigest = plan.Version, plan.ChartDigest
	up.Revision, up.RevisionDeployed = plan.Revision, plan.RevisionDeployed
	_, err = f.core.HelmUpgrade(ctx, up)
	assert.Equal(t, apierr.Conflict, codeOf(t, err))
}
