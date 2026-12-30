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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	v1 "helm.sh/helm/v4/pkg/release/v1"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/applog"
	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/helm"
	"github.com/SeptBlast/spar/internal/helm/helmtest"
)

// onDetail runs hook once, before the first entry whose detail starts with
// prefix is written.
type onDetail struct {
	audit.Logger
	prefix string
	hook   *func()
}

func (o onDetail) Record(e audit.Entry) error {
	if h := *o.hook; h != nil && strings.HasPrefix(e.Detail, o.prefix) {
		*o.hook = nil
		h()
	}
	return o.Logger.Record(e)
}

// anotherClientUpgrades stores a deployed revision after the latest one, as
// `helm upgrade` would.
func anotherClientUpgrades(t *testing.T, f *fixture) {
	t.Helper()
	conn, found := f.core.clusters.Get("dev")
	require.True(t, found)
	cfg, err := f.core.helmConfig(conn, "team", helm.NewGate(func() error { return nil }))
	require.NoError(t, err)
	last, err := cfg.Releases.Last("app")
	require.NoError(t, err)
	next := *last.(*v1.Release)
	info := *next.Info
	info.Status, info.LastDeployed = rcommon.StatusDeployed, time.Now()
	next.Info, next.Version = &info, next.Version+1
	require.NoError(t, cfg.Releases.Create(&next))
}

// The start entry of an automatic undo takes a while to write; another client
// takes the release over meanwhile.
func TestHelmAutomaticUndoLeavesAReleaseChangedDuringItsAudit(t *testing.T) {
	for name, tc := range map[string]struct {
		installed bool
		want      []string
	}{
		"uninstall": {want: []string{"failed", "deployed"}},
		"rollback":  {installed: true, want: []string{"deployed", "failed", "deployed"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, k := newHelmFixture(t)
			ctx := context.Background()
			if tc.installed {
				ok(t, f)(f.core.HelmInstall(ctx, installReq("dev")))
			}
			f.audit.reset()
			forget(k)
			hook := func() { anotherClientUpgrades(t, f) }
			f.core.audit = onDetail{f.audit, "start automatic", &hook}
			k.block = make(chan struct{})
			var id string
			var err error
			if tc.installed {
				req := upgradeReq("dev", "replicas: 3")
				req.RollbackOnFailure = true
				id, err = f.core.HelmUpgrade(ctx, req)
			} else {
				req := installReq("dev")
				req.RollbackOnFailure = true
				id, err = f.core.HelmInstall(ctx, req)
			}
			require.NoError(t, err)
			waitFor(t, k, "wait")
			require.NoError(t, f.core.CloseSession(ctx, id))
			close(k.block)
			failure, _ := finished(t, f, id)

			require.NotNil(t, failure)
			assert.Contains(t, failure.Message, "not rolled back: the latest revision is not the one this action created")
			assert.Equal(t, tc.want, statuses(t, f, "dev"))
			assert.NotContains(t, k.log(), "delete")
			assert.Contains(t, strings.Join(auditLines(f), "\n"), "notRolledBack=not-ours")
		})
	}
}

// heldRepo adds the repository "slow", whose chart download waits for release.
func heldRepo(t *testing.T, f *fixture) (hit chan struct{}, release chan struct{}) {
	t.Helper()
	inner := helmtest.Repo(t, testChart, "0.5.0")
	release, hit = make(chan struct{}), make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".tgz") {
			hit <- struct{}{}
			<-release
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
	return hit, release
}

func TestHelmReloadDuringChartDownloadStartsNothing(t *testing.T) {
	f, k := newHelmFixture(t)
	hit, release := heldRepo(t, f)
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
	require.NoError(t, f.core.FrontendReady(context.Background()))
	close(release)
	got := <-done
	if got.err == nil {
		_, _ = finished(t, f, got.id)
	}
	assert.Equal(t, apierr.Invalid, codeOf(t, got.err))
	releases, err := f.core.HelmReleases(context.Background(), "dev", "")
	require.NoError(t, err)
	assert.Empty(t, releases)
	assert.Empty(t, k.log())
	require.Len(t, f.audit.all(), 1)
	assert.Equal(t, "error", f.audit.all()[0].Result)
	assert.Equal(t, "invalid: the page was reloaded", f.audit.all()[0].Error)
}

// The new page has no tab to watch or stop a Helm action from: a reload stops
// it, and does not undo it.
func TestHelmReloadStopsTheActionWithoutUndoingIt(t *testing.T) {
	f, k := newHelmFixture(t)
	ctx := context.Background()
	ok(t, f)(f.core.HelmInstall(ctx, installReq("dev")))
	f.audit.reset()
	forget(k)
	k.block = make(chan struct{})
	req := upgradeReq("dev", "replicas: 3")
	req.RollbackOnFailure = true
	id, err := f.core.HelmUpgrade(ctx, req)
	require.NoError(t, err)
	waitFor(t, k, "wait")
	require.NoError(t, f.core.FrontendReady(ctx))
	close(k.block)
	failure, _ := finished(t, f, id)

	require.NotNil(t, failure)
	assert.Contains(t, failure.Message, "not rolled back: the page was reloaded")
	assert.Equal(t, []string{"deployed", "failed"}, statuses(t, f, "dev"))
	assert.Contains(t, strings.Join(auditLines(f), "\n"), "helm-upgrade error cancelled")
}

func TestHelmReloadStopsARunningAutomaticUndo(t *testing.T) {
	f, k := newHelmFixture(t)
	ctx := context.Background()
	ok(t, f)(f.core.HelmInstall(ctx, installReq("dev")))
	f.audit.reset()
	forget(k)
	hook := func() { require.NoError(t, f.core.FrontendReady(ctx)) }
	f.core.audit = onDetail{f.audit, "start automatic", &hook}
	k.block = make(chan struct{})
	req := upgradeReq("dev", "replicas: 3")
	req.RollbackOnFailure = true
	id, err := f.core.HelmUpgrade(ctx, req)
	require.NoError(t, err)
	waitFor(t, k, "wait")
	require.NoError(t, f.core.CloseSession(ctx, id))
	close(k.block)
	_, _ = finished(t, f, id)

	require.Eventually(t, func() bool { return len(auditLines(f)) == 4 }, 5*time.Second, time.Millisecond)
	assert.Equal(t, []string{"deployed", "failed"}, statuses(t, f, "dev"))
	assert.Contains(t, strings.Join(auditLines(f), "\n"), "helm-rollback error cancelled")
}

// Query strings and fragments carry tokens: neither the audit log nor
// spar.log gets them.
func TestHelmRepositoryURLSecretsStayOutOfTheLogs(t *testing.T) {
	f, _ := newHelmFixture(t)
	prevLogger, prevOut, prevFlags := slog.Default(), log.Writer(), log.Flags()
	t.Setenv(applog.LevelEnv, "debug")
	home := t.TempDir()
	closeLog, err := applog.Setup(home)
	require.NoError(t, err)
	t.Cleanup(func() {
		closeLog()
		slog.SetDefault(prevLogger)
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
	})
	// An invalid entry makes the SDK log the repository's URL.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "apiVersion: v1\nentries:\n  bad:\n  - null\n")
	}))
	t.Cleanup(srv.Close)
	require.NoError(t, f.core.HelmAddRepo(context.Background(),
		HelmRepoSpec{Name: "tokened", URL: srv.URL + "/charts?access_token=hunter2#frag-hunter3"}))
	err = f.core.HelmAddRepo(context.Background(),
		HelmRepoSpec{Name: "opaque", URL: "user:hunter4@example.com/charts"})
	assert.Equal(t, apierr.Invalid, codeOf(t, err))

	b, err := os.ReadFile(filepath.Join(applog.Dir(home), "spar.log"))
	require.NoError(t, err)
	require.Contains(t, string(b), "skipping loading invalid entry")
	for _, secret := range []string{"hunter2", "hunter3", "hunter4"} {
		assert.NotContains(t, string(b), secret, "spar.log")
		assert.NotContains(t, audited(t, f), secret, "audit log")
	}
	assert.Contains(t, audited(t, f), "url="+srv.URL+"/charts")
}
