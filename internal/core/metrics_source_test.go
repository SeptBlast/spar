package core

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/metrics"
)

type fakeSecrets struct {
	mu     sync.Mutex
	values map[string]string
}

func (s *fakeSecrets) Get(account string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.values[account], nil
}

func (s *fakeSecrets) Set(account, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if value == "" {
		delete(s.values, account)
		return nil
	}
	s.values[account] = value
	return nil
}

// prom is a fake Prometheus, or an API server proxying to one.
type prom struct {
	*httptest.Server
	mu     sync.Mutex
	tenant []string
	paths  []string
	auth   []string
	status int
}

func newProm(t *testing.T) *prom {
	t.Helper()
	p := &prom{status: http.StatusOK}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.paths = append(p.paths, r.URL.Path)
		p.tenant = append(p.tenant, r.Header.Get("X-Scope-OrgID"))
		p.auth = append(p.auth, r.Header.Get("Authorization"))
		status := p.status
		p.mu.Unlock()
		if status != http.StatusOK {
			http.Error(w, "refused", status)
			return
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"1"]}]}}`))
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *prom) requests() ([]string, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.paths...), append([]string(nil), p.auth...)
}

func (p *prom) tenants() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.tenant...)
}

func (p *prom) setStatus(status int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status = status
}

// metricsFixture is a fixture whose "dev" API server is p, with a fake
// Keychain.
func metricsFixture(t *testing.T, p *prom) (*fixture, *fakeSecrets) {
	t.Helper()
	f := newFixture(t)
	secrets := &fakeSecrets{values: map[string]string{}}
	f.core.secrets = secrets
	conn, ok := f.core.clusters.Get("dev")
	require.True(t, ok)
	conn.REST = &rest.Config{Host: p.URL}
	return f, secrets
}

func promService(ns, name string) *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: map[string]string{"operated-prometheus": "true"}},
		Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "web", Port: 9090}}},
	}
}

func setSource(t *testing.T, f *fixture, id string, src config.MetricsSource) {
	t.Helper()
	tags := f.core.tags(id)
	tags.Metrics = &src
	require.NoError(t, f.core.SetClusterTags(context.Background(), id, tags))
}

// metricsClient is resolvedMetrics without the source.
func (c *Core) metricsClient(ctx context.Context, clusterID string) (metrics.Client, MetricsSourceStatus, error) {
	client, st, _, err := c.resolvedMetrics(ctx, clusterID)
	return client, st, err
}

func serviceLists(f *fixture) int {
	n := 0
	for _, a := range f.clusters["dev"].kube.Actions() {
		if _, ok := a.(k8stesting.ListAction); ok && a.GetResource().Resource == "services" {
			n++
		}
	}
	return n
}

// target is what a user sees of a cluster when typing its secret.
func target(f *fixture, id string) MetricsSecretTarget {
	for _, c := range f.core.clusters.List() {
		if c.ID == id {
			return MetricsSecretTarget{File: c.File, Context: c.Name, Origin: c.Tags.MetricsSource().URL}
		}
	}
	return MetricsSecretTarget{}
}

func TestMetricsSource_DetectsOncePerConnection(t *testing.T) {
	p := newProm(t)
	f, _ := metricsFixture(t, p)
	seedKube(t, f, promService("monitoring", "prometheus-operated"))
	ctx := context.Background()

	for range 2 {
		st, err := f.core.MetricsSource(ctx, "dev")
		require.NoError(t, err)
		assert.Equal(t, MetricsSourceStatus{Mode: "service", Origin: "detected", Endpoint: "monitoring/prometheus-operated:web", DCGM: true}, st)
	}
	assert.Equal(t, 1, serviceLists(f))
	paths, _ := p.requests()
	require.Len(t, paths, 3, "a probe each, and one DCGM detection for the connection")
	assert.Equal(t, "/api/v1/namespaces/monitoring/services/prometheus-operated:web/proxy/api/v1/query", paths[0])
}

func TestMetricsSource_NoneAndSeveral(t *testing.T) {
	p := newProm(t)
	f, _ := metricsFixture(t, p)
	client, st, err := f.core.metricsClient(context.Background(), "dev")
	require.NoError(t, err)
	assert.Nil(t, client)
	assert.Equal(t, MetricsSourceStatus{Mode: "none", Origin: "detected", Problem: "No Prometheus found"}, st)

	f, _ = metricsFixture(t, p)
	seedKube(t, f, promService("a", "prometheus-operated"), promService("b", "prometheus-operated"))
	st, err = f.core.MetricsSource(context.Background(), "dev")
	require.NoError(t, err)
	assert.Equal(t, "none", st.Mode)
	assert.Equal(t, []string{"a/prometheus-operated:web", "b/prometheus-operated:web"}, st.Candidates)
	assert.Equal(t, "Several Prometheus services found; choose one in Settings", st.Problem)
	paths, _ := p.requests()
	assert.Empty(t, paths)
}

func TestMetricsSource_ForbiddenServiceList(t *testing.T) {
	f, _ := metricsFixture(t, newProm(t))
	fail(f, "list", "services", forbidden("services"))
	st, err := f.core.MetricsSource(context.Background(), "dev")
	require.NoError(t, err)
	assert.Equal(t, "No permission to list Services; set the source in Settings", st.Problem)
}

func TestMetricsSource_RejectedCredentialsKeepClusterHealth(t *testing.T) {
	p := newProm(t)
	p.status = http.StatusUnauthorized
	f, _ := metricsFixture(t, p)
	setSource(t, f, "dev", config.MetricsSource{Mode: "service", Namespace: "m", Service: "p", Port: "web", Tenant: "t"})

	st, err := f.core.MetricsSource(context.Background(), "dev")
	require.NoError(t, err)
	assert.Equal(t, MetricsSourceStatus{Mode: "service", Origin: "configured", Endpoint: "m/p:web", Tenant: true,
		Problem: "Prometheus rejected the credentials"}, st)
	assert.Equal(t, cluster.Ready, stateOf(f, "dev"))
}

// A credential plugin that fails is the user's credential, not Prometheus's:
// the cluster expires so that nothing runs it again (ADR 0008).
func TestMetricsSource_FailingPluginExpiresTheCluster(t *testing.T) {
	p := newProm(t)
	f, _ := metricsFixture(t, p)
	conn, ok := f.core.clusters.Get("dev")
	require.True(t, ok)
	conn.ExecAuth = true
	conn.REST = &rest.Config{Host: p.URL, ExecProvider: &clientcmdapi.ExecConfig{
		Command: "false", APIVersion: "client.authentication.k8s.io/v1", InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
	}}
	setSource(t, f, "dev", config.MetricsSource{Mode: "service", Namespace: "m", Service: "p", Port: "web"})

	_, err := f.core.MetricsSource(context.Background(), "dev")
	require.Error(t, err)
	assert.Equal(t, apierr.AuthExpired, codeOf(t, err))
	assert.Equal(t, cluster.AuthExpired, stateOf(f, "dev"))
}

func TestSetMetricsSecret_NeverInConfigOrAudit(t *testing.T) {
	p := newProm(t)
	f, secrets := metricsFixture(t, p)
	log := filepath.Join(f.dir, "audit.jsonl")
	logger, err := audit.NewFileLogger(log)
	require.NoError(t, err)
	t.Cleanup(func() { _ = logger.Close() })
	f.core.audit = logger
	ctx := context.Background()
	setSource(t, f, "dev", config.MetricsSource{Mode: "url", URL: p.URL, Auth: "bearer"})

	st, err := f.core.MetricsSource(ctx, "dev")
	require.NoError(t, err)
	assert.False(t, st.SecretSet)
	assert.Equal(t, "No token saved; enter it in Settings", st.Problem)
	paths, _ := p.requests()
	assert.Empty(t, paths, "nothing is sent without the token")

	require.NoError(t, f.core.SetMetricsSecret(ctx, "dev", "s3cret\n", target(f, "dev")))
	st, err = f.core.MetricsSource(ctx, "dev")
	require.NoError(t, err)
	assert.True(t, st.SecretSet)
	assert.Empty(t, st.Problem)
	_, sent := p.requests()
	assert.Equal(t, []string{"Bearer s3cret", "Bearer s3cret"}, sent, "the probe and the DCGM detection")

	settings, err := f.core.GetSettings(ctx)
	require.NoError(t, err)
	for _, v := range []any{st, settings} {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		assert.NotContains(t, string(b), "s3cret")
	}
	for _, file := range []string{filepath.Join(f.dir, "config.yaml"), log} {
		b, err := os.ReadFile(file)
		require.NoError(t, err)
		assert.NotContains(t, string(b), "s3cret", file)
	}
	b, err := os.ReadFile(log)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"verb":"set-metrics-secret"`)

	require.NoError(t, f.core.SetMetricsSecret(ctx, "dev", "", target(f, "dev")))
	assert.Empty(t, secrets.values)
	st, err = f.core.MetricsSource(ctx, "dev")
	require.NoError(t, err)
	assert.False(t, st.SecretSet)
}

// The URL is edited from the webview, so a saved secret goes only to the
// origin it was saved for.
func TestMetricsSecretStaysWithItsOrigin(t *testing.T) {
	p, other := newProm(t), newProm(t)
	f, _ := metricsFixture(t, p)
	ctx := context.Background()
	src := config.MetricsSource{Mode: "url", URL: p.URL, Auth: "basic", Username: "u"}
	setSource(t, f, "dev", src)
	require.NoError(t, f.core.SetMetricsSecret(ctx, "dev", "s3cret", target(f, "dev")))

	moved := src
	moved.URL = other.URL
	st, err := f.core.TestMetricsSource(ctx, "dev", moved, "")
	require.NoError(t, err)
	assert.False(t, st.SecretSet)
	assert.Equal(t, "No password saved; enter it in Settings", st.Problem)
	setSource(t, f, "dev", moved)
	st, err = f.core.MetricsSource(ctx, "dev")
	require.NoError(t, err)
	assert.False(t, st.SecretSet)
	paths, _ := other.requests()
	assert.Empty(t, paths)

	// A look-alike host that net/http would send elsewhere is not the origin:
	// it is refused outright.
	india := config.MetricsSource{Mode: "url", URL: "https://prom.acme-india.example", Auth: "bearer"}
	setSource(t, f, "dev", india)
	require.NoError(t, f.core.SetMetricsSecret(ctx, "dev", "s3cret", target(f, "dev")))
	india.URL = "https://prom.acme-\u0130ndia.example"
	_, err = f.core.TestMetricsSource(ctx, "dev", india, "")
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
}

func TestSetClusterTags_RefusedURLIsNotAuditedWhole(t *testing.T) {
	f, _ := metricsFixture(t, newProm(t))
	log := filepath.Join(f.dir, "audit.jsonl")
	logger, err := audit.NewFileLogger(log)
	require.NoError(t, err)
	t.Cleanup(func() { _ = logger.Close() })
	for _, url := range []string{
		"https:/user:hunter2@prom.example", "https:///user:hunter2@prom.example",
		"https://user:hunter2@prom.example", "https://prom.example?token=hunter2", "user:hunter2@prom.example",
		"https://prom.example/" + strings.Repeat("a", 4000) + "?token=hunter2",
	} {
		f.audit.reset()
		f.core.audit = f.audit
		src := config.MetricsSource{Mode: "url", URL: url}
		err := f.core.SetClusterTags(context.Background(), "dev", config.ClusterTags{Metrics: &src})
		assert.Equal(t, apierr.Invalid, codeOf(t, err))
		entries := f.audit.all()
		require.Len(t, entries, 1)
		assert.Contains(t, entries[0].Detail, "metrics source changed")
		assert.NotContains(t, entries[0].Detail+entries[0].Error, "hunter2")
		assert.Less(t, len(entries[0].Detail), 400)
		assert.Contains(t, entries[0].Detail, "url refused")

		f.core.audit = logger
		require.Error(t, f.core.SetClusterTags(context.Background(), "dev", config.ClusterTags{Metrics: &src}))
	}
	b, err := os.ReadFile(log)
	require.NoError(t, err)
	assert.Contains(t, string(b), "url refused")
	assert.NotContains(t, string(b), "hunter2")
	// Only a URL the mode uses is logged: another mode's is never validated.
	f.core.audit = f.audit
	f.audit.reset()
	setSource(t, f, "dev", config.MetricsSource{Mode: "off", URL: "prom.example/user:hunter2@x"})
	assert.NotContains(t, f.audit.all()[0].Detail, "hunter2")
}

// statusServer is an API server that answers the service proxy with its own
// 401 Status, and SelfSubjectReview with reviewStatus.
func statusServer(t *testing.T, reviewStatus int, reviews *atomic.Int64) *httptest.Server {
	t.Helper()
	const unauthorized = `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"Unauthorized","reason":"Unauthorized","code":401}`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "selfsubjectreviews") {
			reviews.Add(1)
			w.WriteHeader(reviewStatus)
			if reviewStatus == http.StatusCreated {
				_, _ = w.Write([]byte(`{"kind":"SelfSubjectReview","apiVersion":"authentication.k8s.io/v1"}`))
				return
			}
			if reviewStatus != http.StatusUnauthorized {
				_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","message":"etcd is down"}`))
				return
			}
		} else {
			w.WriteHeader(http.StatusUnauthorized)
		}
		_, _ = w.Write([]byte(unauthorized))
	}))
	t.Cleanup(s.Close)
	return s
}

// A 401 that claims to be the API server's is checked with a direct call: the
// user's credential has expired only if that is refused too.
func TestMetricsSource_APIServer401(t *testing.T) {
	for _, tc := range []struct {
		name   string
		review int
		state  cluster.State
		runs   int
	}{
		{"genuine", http.StatusUnauthorized, cluster.AuthExpired, 2},
		{"forged by the proxied service", http.StatusCreated, cluster.Ready, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reviews atomic.Int64
			s := statusServer(t, tc.review, &reviews)
			f, _ := metricsFixture(t, newProm(t))
			runs := filepath.Join(t.TempDir(), "runs")
			plugin := filepath.Join(t.TempDir(), "plugin.sh")
			require.NoError(t, os.WriteFile(plugin, []byte("#!/bin/sh\necho run >>"+runs+
				"\necho '{\"apiVersion\":\"client.authentication.k8s.io/v1\",\"kind\":\"ExecCredential\",\"status\":{\"token\":\"t\"}}'\n"), 0o700))
			conn, ok := f.core.clusters.Get("dev")
			require.True(t, ok)
			conn.ExecAuth = true
			conn.REST = &rest.Config{Host: s.URL, ExecProvider: &clientcmdapi.ExecConfig{
				Command: plugin, APIVersion: "client.authentication.k8s.io/v1", InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
			}}
			kube, err := kubernetes.NewForConfig(conn.REST)
			require.NoError(t, err)
			conn.Kube = kube
			setSource(t, f, "dev", config.MetricsSource{Mode: "service", Namespace: "m", Service: "p", Port: "web"})

			st, err := f.core.MetricsSource(context.Background(), "dev")
			if tc.state == cluster.AuthExpired {
				assert.Equal(t, apierr.AuthExpired, codeOf(t, err))
			} else {
				require.NoError(t, err)
				assert.Equal(t, "Prometheus rejected the credentials", st.Problem)
			}
			assert.Equal(t, tc.state, stateOf(f, "dev"))
			assert.EqualValues(t, 1, reviews.Load())
			b, err := os.ReadFile(runs)
			require.NoError(t, err)
			assert.Equal(t, tc.runs, strings.Count(string(b), "run"), "only the direct call may run the plugin again")
		})
	}
}

// forgedFixture is a fixture whose service proxy answers with a 401 Status,
// and whose SelfSubjectReview answers review.
func forgedFixture(t *testing.T, review int) (*fixture, *atomic.Int64) {
	t.Helper()
	reviews := &atomic.Int64{}
	s := statusServer(t, review, reviews)
	f, _ := metricsFixture(t, newProm(t))
	conn, ok := f.core.clusters.Get("dev")
	require.True(t, ok)
	conn.REST = &rest.Config{Host: s.URL}
	kube, err := kubernetes.NewForConfig(conn.REST)
	require.NoError(t, err)
	conn.Kube = kube
	setSource(t, f, "dev", config.MetricsSource{Mode: "service", Namespace: "m", Service: "p", Port: "web"})
	return f, reviews
}

func TestMetricsSource_AcceptedReviewIsReusedForAMinute(t *testing.T) {
	f, reviews := forgedFixture(t, http.StatusCreated)
	problem := func() string {
		st, err := f.core.MetricsSource(context.Background(), "dev")
		require.NoError(t, err)
		return st.Problem
	}
	for range 2 {
		assert.Equal(t, "Prometheus rejected the credentials", problem())
	}
	assert.EqualValues(t, 1, reviews.Load())

	seen := f.core.metricsReviews["dev"]
	seen.at = seen.at.Add(-metricsReviewTTL)
	f.core.metricsReviews["dev"] = seen
	problem()
	assert.EqualValues(t, 2, reviews.Load(), "asked again after the window")

	// A new connection is asked about afresh.
	require.NoError(t, f.core.DisconnectCluster(context.Background(), "dev"))
	assert.Empty(t, f.core.metricsReviews)
}

func TestMetricsSource_InconclusiveReview(t *testing.T) {
	f, reviews := forgedFixture(t, http.StatusInternalServerError)
	for range 2 {
		st, err := f.core.MetricsSource(context.Background(), "dev")
		require.NoError(t, err)
		assert.Equal(t, "Could not confirm who refused the request", st.Problem)
	}
	assert.EqualValues(t, 2, reviews.Load(), "nothing to remember")
	assert.Equal(t, cluster.Ready, stateOf(f, "dev"))
}

func TestProxiedMetrics_QueryRange(t *testing.T) {
	p := newProm(t)
	f, _ := metricsFixture(t, p)
	conn, ok := f.core.clusters.Get("dev")
	require.True(t, ok)
	conn.ExecAuth = true
	setSource(t, f, "dev", config.MetricsSource{Mode: "service", Namespace: "m", Service: "p", Port: "web"})
	client, _, err := f.core.metricsClient(context.Background(), "dev")
	require.NoError(t, err)

	got, err := client.QueryRange(context.Background(), "up", time.Unix(0, 0), time.Unix(60, 0), time.Minute)
	require.NoError(t, err)
	assert.Len(t, got.Series, 1)
	paths, _ := p.requests()
	assert.Equal(t, []string{"/api/v1/namespaces/m/services/p:web/proxy/api/v1/query_range"}, paths)

	p.setStatus(http.StatusServiceUnavailable)
	_, err = client.QueryRange(context.Background(), "up", time.Unix(0, 0), time.Unix(60, 0), time.Minute)
	assert.Equal(t, apierr.Unreachable, codeOf(t, err))
	assert.Equal(t, cluster.Ready, stateOf(f, "dev"))
}

// Auto-detection keeps the configured tenant.
func TestMetricsSource_DetectedWithTenant(t *testing.T) {
	p := newProm(t)
	f, _ := metricsFixture(t, p)
	seedKube(t, f, promService("monitoring", "prometheus-operated"))
	setSource(t, f, "dev", config.MetricsSource{Tenant: "t1"})

	st, err := f.core.MetricsSource(context.Background(), "dev")
	require.NoError(t, err)
	assert.True(t, st.Tenant)
	assert.Equal(t, []string{"t1", "t1"}, p.tenants(), "the probe and the DCGM detection")
}

// "Nothing found" and "not allowed to look" are asked again after a while;
// Prometheus may be installed, or access granted, later.
func TestMetricsSource_AbsentDetectionExpires(t *testing.T) {
	f, _ := metricsFixture(t, newProm(t))
	ctx := context.Background()
	_, st, err := f.core.metricsClient(ctx, "dev")
	require.NoError(t, err)
	assert.Equal(t, "No Prometheus found", st.Problem)
	seedKube(t, f, promService("monitoring", "prometheus-operated"))
	_, st, err = f.core.metricsClient(ctx, "dev")
	require.NoError(t, err)
	assert.Equal(t, "none", st.Mode, "still trusted")

	f.core.metricsSources["dev"].at = time.Now().Add(-metricsAbsentTTL)
	_, st, err = f.core.metricsClient(ctx, "dev")
	require.NoError(t, err)
	assert.Equal(t, "service", st.Mode)
	f.core.metricsSources["dev"].at = time.Now().Add(-metricsAbsentTTL)
	_, _, err = f.core.metricsClient(ctx, "dev")
	require.NoError(t, err)
	assert.Equal(t, 4, serviceLists(f), "three rules found nothing, then the first found it; then it is kept")
}

func TestMetricsSource_NoneInTheContextNamespace(t *testing.T) {
	f, _ := metricsFixture(t, newProm(t))
	f.clusters["dev"].kube.PrependReactor("list", "services", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.GetNamespace() == "" {
			return true, nil, forbidden("services")
		}
		return false, nil, nil
	})
	namespace := "team-a"
	require.NoError(t, f.core.SetContextNamespace(context.Background(), filepath.Join(f.dir, "kubeconfig"), "dev", namespace))
	require.NoError(t, f.core.ConnectCluster(context.Background(), "dev"))
	conn, ok := f.core.clusters.Get("dev")
	require.True(t, ok)
	conn.REST = &rest.Config{Host: "http://127.0.0.1:1"}

	st, err := f.core.MetricsSource(context.Background(), "dev")
	require.NoError(t, err)
	assert.Equal(t, "No Prometheus found in namespace team-a", st.Problem)
}

func TestSetMetricsSecret_BlankIsAuditedAsDeleted(t *testing.T) {
	f, secrets := metricsFixture(t, newProm(t))
	secrets.values["dev"] = "x"
	setSource(t, f, "dev", config.MetricsSource{Mode: "url", URL: "https://prom.example"})
	f.audit.reset()
	require.NoError(t, f.core.SetMetricsSecret(context.Background(), "dev", "  \n", target(f, "dev")))
	assert.Empty(t, secrets.values)
	entries := f.audit.all()
	require.Len(t, entries, 1)
	assert.Equal(t, "deleted", entries[0].Detail)
}

func TestSaveSettings_MetricsErrorNamesTheCluster(t *testing.T) {
	f, _ := metricsFixture(t, newProm(t))
	s, err := f.core.GetSettings(context.Background())
	require.NoError(t, err)
	s.Clusters = map[string]config.ClusterTags{"dev": {Metrics: &config.MetricsSource{Mode: "bogus"}}, "ro": {ReadOnly: true}, "prod": {Production: true}}
	err = f.core.SaveSettings(context.Background(), s)
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	assert.Contains(t, msgOf(t, err), `cluster "dev": the metrics mode`)
}

func TestTestMetricsSource_DoesNotStore(t *testing.T) {
	p := newProm(t)
	f, secrets := metricsFixture(t, p)
	ctx := context.Background()
	src := config.MetricsSource{Mode: "url", URL: p.URL, Auth: "bearer"}

	st, err := f.core.TestMetricsSource(ctx, "dev", src, "typed")
	require.NoError(t, err)
	assert.Equal(t, "url", st.Mode)
	assert.Empty(t, st.Problem)
	assert.False(t, st.SecretSet)
	_, sent := p.requests()
	assert.Equal(t, []string{"Bearer typed", "Bearer typed"}, sent)
	assert.Empty(t, secrets.values)
	assert.Nil(t, f.core.tags("dev").Metrics)

	_, err = f.core.TestMetricsSource(ctx, "dev", config.MetricsSource{Mode: "url", URL: "http://prom.example"}, "typed")
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
}

func TestMetricsSourceRefusals(t *testing.T) {
	f, _ := metricsFixture(t, newProm(t))
	ctx := context.Background()

	err := f.core.SetMetricsSecret(ctx, "dev", "s3cret", target(f, "dev"))
	assert.Equal(t, apierr.Invalid, codeOf(t, err), "no URL source to bind it to")
	assert.NotContains(t, err.Error(), "s3cret")
	assert.Equal(t, apierr.NotFound, codeOf(t, f.core.SetMetricsSecret(ctx, "nope", "x", target(f, "nope"))))
	// A read-only cluster's local credential may be set.
	setSource(t, f, "ro", config.MetricsSource{Mode: "url", URL: "https://prom.example", Auth: "bearer"})
	tags := f.core.tags("ro")
	require.True(t, tags.ReadOnly)
	assert.NoError(t, f.core.SetMetricsSecret(ctx, "ro", "x", target(f, "ro")))

	bad := config.MetricsSource{Mode: "url", URL: "http://prom.example"}
	err = f.core.SetClusterTags(ctx, "dev", config.ClusterTags{Metrics: &bad})
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	s, err := f.core.GetSettings(ctx)
	require.NoError(t, err)
	s.Clusters = map[string]config.ClusterTags{"dev": {Metrics: &bad}, "ro": tags, "prod": {Production: true}}
	assert.Equal(t, apierr.Invalid, codeOf(t, f.core.SaveSettings(ctx, s)))
	assert.Nil(t, f.core.tags("dev").Metrics)
}

func TestMetricsSource_NotConnected(t *testing.T) {
	p := newProm(t)
	f := newFixtureWith(t, false)
	f.core.secrets = &fakeSecrets{values: map[string]string{}}
	ctx := context.Background()

	_, err := f.core.MetricsSource(ctx, "dev")
	assert.Equal(t, apierr.Unreachable, codeOf(t, err))
	// A direct URL is described without being contacted.
	setSource(t, f, "dev", config.MetricsSource{Mode: "url", URL: p.URL})
	st, err := f.core.MetricsSource(ctx, "dev")
	require.NoError(t, err)
	assert.Equal(t, "url", st.Mode)
	setSource(t, f, "dev", config.MetricsSource{Mode: "off"})
	st, err = f.core.MetricsSource(ctx, "dev")
	require.NoError(t, err)
	assert.Equal(t, MetricsSourceStatus{Mode: "none", Origin: "configured", Problem: "Metrics are turned off for this cluster"}, st)
	paths, _ := p.requests()
	assert.Empty(t, paths)
	assert.Zero(t, f.dials.Load())

	_, err = f.core.MetricsSource(ctx, "nope")
	var ae *apierr.Error
	require.True(t, errors.As(err, &ae))
	assert.Equal(t, apierr.NotFound, ae.Code)
}

// The ID a secret was typed for may name another context, or point elsewhere,
// by the time it arrives. Every cluster here shares one URL, so each part of
// the expectation is the only thing that catches its case.
func TestSetMetricsSecret_RefusesAChangedCluster(t *testing.T) {
	f, secrets := metricsFixture(t, newProm(t))
	ctx := context.Background()
	src := config.MetricsSource{Mode: "url", URL: "https://Prom.example:443/a", Auth: "bearer"}
	setSource(t, f, "dev", src)
	seen := target(f, "dev")
	// A browser's origin has no default port and a lower-case host.
	seen.Origin = "https://prom.example"
	require.NoError(t, f.core.SetMetricsSecret(ctx, "dev", "kept", seen))
	stored := maps.Clone(secrets.values)

	for name, change := range map[string]func(*MetricsSecretTarget){
		"file":    func(e *MetricsSecretTarget) { e.File += ".other" },
		"context": func(e *MetricsSecretTarget) { e.Context = "prod" },
		"origin":  func(e *MetricsSecretTarget) { e.Origin = "https://elsewhere.example" },
		"nothing": func(e *MetricsSecretTarget) { *e = MetricsSecretTarget{} },
	} {
		for _, secret := range []string{"new", ""} {
			expect := seen
			change(&expect)
			f.audit.reset()
			err := f.core.SetMetricsSecret(ctx, "dev", secret, expect)
			assert.Equal(t, apierr.Conflict, codeOf(t, err), "%s %q", name, secret)
			want := "The cluster changed: enter the password or token again"
			if name == "origin" {
				want = "The URL changed: enter the password or token again"
			}
			assert.Equal(t, want, msgOf(t, err), "%s %q", name, secret)
			assert.Equal(t, stored, secrets.values, "%s %q", name, secret)
			assert.Equal(t, "error", f.audit.all()[0].Result)
		}
	}
	// Without a saved direct URL there is nothing the origin can match.
	setSource(t, f, "dev", config.MetricsSource{Mode: "off"})
	err := f.core.SetMetricsSecret(ctx, "dev", "", seen)
	assert.Equal(t, apierr.Conflict, codeOf(t, err))
	assert.Equal(t, "The URL changed: enter the password or token again", msgOf(t, err))
	assert.Equal(t, stored, secrets.values)
	// Another context's cluster is reported as changed, whatever its source.
	other := seen
	other.Context = "prod"
	assert.Equal(t, apierr.Conflict, codeOf(t, f.core.SetMetricsSecret(ctx, "dev", "new", other)))
}

// The UI sends the URL as typed as the origin: a browser would rewrite these
// hosts and ports, and metrics.Origin does not.
func TestSetMetricsSecret_URLAsOrigin(t *testing.T) {
	f, secrets := metricsFixture(t, newProm(t))
	for _, url := range []string{"https://[2001:0db8:0:0:0:0:0:1]", "https://10.1", "https://h:", "https://h:0443", "https://Prom.example:443/a"} {
		setSource(t, f, "dev", config.MetricsSource{Mode: "url", URL: url, Auth: "bearer"})
		require.NoError(t, f.core.SetMetricsSecret(context.Background(), "dev", "s", target(f, "dev")), url)
		assert.Equal(t, metrics.Origin(url)+"\ns", secrets.values["dev"])
	}
}
