package metrics

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
)

const vectorReply = `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000.5,"1"]}]}}`

func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

func urlClient(t *testing.T, src config.MetricsSource, secret string) Client {
	t.Helper()
	src.Mode = ModeURL
	c, err := NewURL(src, secret)
	require.NoError(t, err)
	return c
}

func serviceSource(tenant string) config.MetricsSource {
	return config.MetricsSource{Mode: ModeService, Namespace: "monitoring", Service: "prometheus-operated", Port: "web", Tenant: tenant}
}

func apiErr(t *testing.T, err error) *apierr.Error {
	t.Helper()
	var ae *apierr.Error
	require.ErrorAs(t, err, &ae)
	return ae
}

func TestClient_TenantHeader(t *testing.T) {
	var requests atomic.Int64
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		assert.Equal(t, "t1", r.Header.Get("X-Scope-OrgID"))
		_, _ = w.Write([]byte(vectorReply))
	})
	direct := urlClient(t, config.MetricsSource{URL: s.URL, Tenant: "t1"}, "")
	proxied, err := NewService(&rest.Config{Host: s.URL}, serviceSource("t1"))
	require.NoError(t, err)
	for _, c := range []Client{direct, proxied} {
		_, err := c.Query(context.Background(), "vector(1)", time.Time{})
		require.NoError(t, err)
		_, err = c.QueryRange(context.Background(), "up", time.Unix(0, 0), time.Unix(60, 0), 15*time.Second)
		require.NoError(t, err)
	}
	assert.EqualValues(t, 4, requests.Load())
}

func TestClient_ParsesVectorAndMatrix(t *testing.T) {
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "query_range") {
			assert.Equal(t, "up", r.URL.Query().Get("query"))
			assert.Equal(t, "100", r.URL.Query().Get("start"))
			assert.Equal(t, "160", r.URL.Query().Get("end"))
			assert.Equal(t, "15", r.URL.Query().Get("step"))
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"pod":"p"},"values":[[100,"2.5"],[115,"NaN"],[130,"+Inf"]]}]}}`))
			return
		}
		_, _ = w.Write([]byte(vectorReply))
	})
	c := urlClient(t, config.MetricsSource{URL: s.URL + "/prometheus"}, "")

	got, err := c.Query(context.Background(), "vector(1)", time.Time{})
	require.NoError(t, err)
	require.Len(t, got.Series, 1)
	assert.EqualValues(t, 1700000000500, got.Series[0].Points[0].T)
	assert.InDelta(t, 1, *got.Series[0].Points[0].V, 0)

	got, err = c.QueryRange(context.Background(), "up", time.Unix(100, 0), time.Unix(160, 0), 15*time.Second)
	require.NoError(t, err)
	require.Len(t, got.Series, 1)
	assert.Equal(t, map[string]string{"pod": "p"}, got.Series[0].Labels)
	pts := got.Series[0].Points
	require.Len(t, pts, 3)
	assert.InDelta(t, 2.5, *pts[0].V, 0)
	assert.Nil(t, pts[1].V, "NaN is a gap")
	assert.Nil(t, pts[2].V, "Inf is a gap")
}

func TestClient_BasicAndBearer(t *testing.T) {
	var header atomic.Value
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		header.Store(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(vectorReply))
	})
	for _, tc := range []struct {
		src  config.MetricsSource
		want string
	}{
		{config.MetricsSource{URL: s.URL, Auth: AuthBasic, Username: "u"}, "Basic dTpzM2NyZXQ="},
		{config.MetricsSource{URL: s.URL, Auth: AuthBearer}, "Bearer s3cret"},
		{config.MetricsSource{URL: s.URL}, ""},
	} {
		c := urlClient(t, tc.src, "s3cret")
		_, err := c.Query(context.Background(), "vector(1)", time.Time{})
		require.NoError(t, err)
		assert.Equal(t, tc.want, header.Load())
	}
}

func TestClient_ProxyPathHasNoAuthorization(t *testing.T) {
	var path, auth atomic.Value
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		path.Store(r.URL.Path)
		auth.Store(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(vectorReply))
	})
	src := serviceSource("")
	src.Scheme, src.PathPrefix = "https", "/prom/"
	c, err := NewService(&rest.Config{Host: s.URL + "/k8s/c1"}, src)
	require.NoError(t, err)
	_, err = c.Query(context.Background(), "vector(1)", time.Time{})
	require.NoError(t, err)
	assert.Equal(t, "/k8s/c1/api/v1/namespaces/monitoring/services/https:prometheus-operated:web/proxy/prom/api/v1/query", path.Load())
	assert.Empty(t, auth.Load())
}

// execConfig is a kube rest.Config whose credential comes from a plugin that
// records each of its runs in the returned file.
func execConfig(t *testing.T, host string) (*rest.Config, func() int) {
	t.Helper()
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	plugin := filepath.Join(dir, "plugin.sh")
	require.NoError(t, os.WriteFile(plugin, []byte("#!/bin/sh\necho run >>"+runs+
		"\necho '{\"apiVersion\":\"client.authentication.k8s.io/v1\",\"kind\":\"ExecCredential\",\"status\":{\"token\":\"kube-token\"}}'\n"), 0o700))
	cfg := &rest.Config{Host: host, ExecProvider: &clientcmdapi.ExecConfig{
		Command: plugin, APIVersion: "client.authentication.k8s.io/v1", InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
	}}
	return cfg, func() int {
		b, _ := os.ReadFile(runs)
		return strings.Count(string(b), "run")
	}
}

// Review Focus 1: a 401 from behind the service proxy is not the user's
// credential, so client-go must not run the exec plugin again for it.
func TestClient_Rejected401IsNotAuthExpired(t *testing.T) {
	var requests atomic.Int64
	s := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
	})
	cfg, runs := execConfig(t, s.URL)
	proxied, err := NewService(cfg, serviceSource(""))
	require.NoError(t, err)
	for _, c := range []Client{proxied, proxied, urlClient(t, config.MetricsSource{URL: s.URL}, "")} {
		_, err := c.Query(context.Background(), "vector(1)", time.Time{})
		ae := apiErr(t, err)
		assert.Equal(t, apierr.Forbidden, ae.Code)
		assert.Equal(t, "Prometheus rejected the credentials", ae.Message)
	}
	assert.Equal(t, 1, runs(), "only the first credential fetch")
	assert.EqualValues(t, 3, requests.Load())
}

func TestClient_Errors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		code    apierr.Code
		message string
	}{
		{"mimir without tenant", 401, "no org id\n", apierr.Forbidden, "Prometheus needs a tenant"},
		{"403", 403, "nope s3cret", apierr.Forbidden, "Prometheus rejected the credentials"},
		{"missing", 404, "404 page not found s3cret", apierr.NotFound, "No Prometheus API at this address (HTTP 404)"},
		{"unavailable", 503, "s3cret", apierr.Unreachable, "Prometheus is unavailable (HTTP 503)"},
		{"bad query", 400, `{"status":"error","error":"parse error s3cret"}`, apierr.Invalid, "Prometheus refused the query (HTTP 400)"},
		{"redirect", 302, "", apierr.Invalid, "Prometheus redirected the request; configure its final address"},
		{"not json", 200, "<html>s3cret", apierr.Internal, "The reply is not a Prometheus query result"},
		{"error status", 200, `{"status":"error"}`, apierr.Internal, "The reply is not a Prometheus query result"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int64
			s := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.Header().Set("Location", "/elsewhere")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := urlClient(t, config.MetricsSource{URL: s.URL, Auth: AuthBearer}, "s3cret").
				Query(context.Background(), "vector(1)", time.Time{})
			ae := apiErr(t, err)
			assert.Equal(t, tc.code, ae.Code)
			assert.Equal(t, tc.message, ae.Message)
			assert.EqualValues(t, 1, requests.Load())
		})
	}
}

// Only the service client believes a Status body, and only so much of it.
func TestClient_StatusMessages(t *testing.T) {
	long := strings.Repeat("x", 4000)
	s := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","message":"` + long + `"}`))
	})
	_, err := urlClient(t, config.MetricsSource{URL: s.URL}, "").Query(context.Background(), "up", time.Time{})
	assert.Equal(t, "Prometheus rejected the credentials", apiErr(t, err).Message, "a direct URL's body is never repeated")

	proxied, err := NewService(&rest.Config{Host: s.URL}, serviceSource(""))
	require.NoError(t, err)
	_, err = proxied.Query(context.Background(), "up", time.Time{})
	msg := apiErr(t, err).Message
	assert.Contains(t, msg, "The API server refused the service proxy: xxx")
	assert.Less(t, len(msg), 400)
	assert.NotErrorIs(t, err, ErrAPIServerUnauthorized, "a 403 is not a 401")
}

func TestClient_Limits(t *testing.T) {
	t.Run("too much data", func(t *testing.T) {
		s := serve(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(strings.Repeat(" ", maxReplyBytes+1)))
		})
		_, err := urlClient(t, config.MetricsSource{URL: s.URL}, "").Query(context.Background(), "up", time.Time{})
		ae := apiErr(t, err)
		assert.Equal(t, apierr.Invalid, ae.Code)
		assert.Contains(t, ae.Message, "too much data")
	})
	t.Run("series", func(t *testing.T) {
		var series []string
		for i := range maxSeries + 1 {
			series = append(series, fmt.Sprintf(`{"metric":{"i":"%d"},"value":[1,"1"]}`, i))
		}
		s := serve(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[%s]}}`, strings.Join(series, ","))
		})
		got, err := urlClient(t, config.MetricsSource{URL: s.URL}, "").Query(context.Background(), "up", time.Time{})
		require.NoError(t, err)
		assert.Len(t, got.Series, maxSeries)
		assert.True(t, got.Truncated)
	})
	t.Run("timeout", func(t *testing.T) {
		release := make(chan struct{})
		s := serve(t, func(http.ResponseWriter, *http.Request) { <-release })
		t.Cleanup(func() { close(release) })
		c := urlClient(t, config.MetricsSource{URL: s.URL}, "")
		c.(*client).timeout = 20 * time.Millisecond
		_, err := c.Query(context.Background(), "up", time.Time{})
		ae := apiErr(t, err)
		assert.Equal(t, apierr.Unreachable, ae.Code)
		assert.Equal(t, "Prometheus timed out", ae.Message)
	})
}

func TestClient_CAFile(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(vectorReply))
	}))
	t.Cleanup(s.Close)
	home := t.TempDir()
	t.Setenv("HOME", home)
	writePEM(t, filepath.Join(home, "ca.pem"), s.Certificate().Raw)

	_, err := urlClient(t, config.MetricsSource{URL: s.URL}, "").Query(context.Background(), "up", time.Time{})
	assert.Equal(t, apierr.Unreachable, apiErr(t, err).Code, "no skip-verify")
	_, err = urlClient(t, config.MetricsSource{URL: s.URL, CAFile: "~/ca.pem"}, "").Query(context.Background(), "up", time.Time{})
	require.NoError(t, err)

	// A link out of the home directory is refused.
	outside := filepath.Join(t.TempDir(), "ca.pem")
	writePEM(t, outside, s.Certificate().Raw)
	require.NoError(t, os.Symlink(outside, filepath.Join(home, "link.pem")))
	_, err = NewURL(config.MetricsSource{Mode: ModeURL, URL: s.URL, CAFile: "~/link.pem"}, "")
	assert.Equal(t, apierr.Invalid, apiErr(t, err).Code)
}

func TestValidateURL(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	url := func(u string) config.MetricsSource { return config.MetricsSource{Mode: ModeURL, URL: u} }
	ca := func(p string) config.MetricsSource {
		return config.MetricsSource{Mode: ModeURL, URL: "https://prom.example", CAFile: p}
	}
	for _, ok := range []config.MetricsSource{
		{}, {Mode: ModeOff}, {Mode: ModeAuto, Tenant: "a|b"},
		url("http://127.0.0.1:9090"), url("http://localhost:9090/prom"), url("https://prom.example"),
		ca("~/ca.pem"), ca(filepath.Join(home, "x", "ca.pem")),
		{Mode: ModeService, Namespace: "m", Service: "p", Port: "prometheus-http-web"},
		serviceSource(""), {Mode: ModeService, Namespace: "m", Service: "p", Port: "9090", Scheme: "https", PathPrefix: "/prometheus"},
	} {
		assert.NoError(t, Validate(ok), "%+v", ok)
	}
	for _, bad := range []config.MetricsSource{
		url("http://prom.example"), url("http://127.0.0.2"), url("http://localhost.example"), url("ftp://x"), url(""),
		url("https://user:pw@prom.example"), url("https://prom.example?x=1"), url("https://prom.example#f"), url("https://"),
		url("https://prom.acme-\u0130ndia.com"), url("https://prom.acme-%C4%B0ndia.com"),
		ca("/etc/ssl/cert.pem"), ca("~/../ca.pem"), ca("ca.pem"), ca("~"),
		{Mode: "other"},
		{Mode: ModeURL, URL: "https://p", Auth: "digest"},
		{Mode: ModeURL, URL: "https://p", Auth: AuthBasic},
		{Mode: ModeURL, URL: "https://p", Auth: AuthBasic, Username: "a:b"},
		{Mode: ModeURL, URL: "https://p", Tenant: "a\r\nX: y"},
		{Mode: ModeService, Namespace: "m", Service: "p"},
		{Mode: ModeService, Namespace: "m/x", Service: "p", Port: "web"},
		{Mode: ModeService, Namespace: "m", Service: "../p", Port: "web"},
		{Mode: ModeService, Namespace: "m", Service: "p", Port: "70000"},
		{Mode: ModeService, Namespace: "m", Service: "p", Port: "web", Scheme: "ftp"},
		{Mode: ModeService, Namespace: "m", Service: "p", Port: "web", PathPrefix: "/a/../../.."},
		{Mode: ModeService, Namespace: "m", Service: "p", Port: "web", PathPrefix: "/a?x"},
		{Mode: ModeService, Namespace: "m", Service: "p", Port: "web", Auth: AuthBearer},
	} {
		err := Validate(bad)
		if assert.Error(t, err, "%+v", bad) {
			assert.Equal(t, apierr.Invalid, apiErr(t, err).Code)
		}
	}
}

func writePEM(t *testing.T, path string, der []byte) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
}

// GPU reads join every GPU of a cluster, so the chart's series cap is not theirs.
func TestClient_InstantKeepsEverySeries(t *testing.T) {
	var series []string
	for i := range maxSeries * 3 {
		series = append(series, fmt.Sprintf(`{"metric":{"i":"%d"},"value":[1,"1"]}`, i))
	}
	s := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[%s]}}`, strings.Join(series, ","))
	})
	got, err := urlClient(t, config.MetricsSource{URL: s.URL}, "").Instant(context.Background(), "up")
	require.NoError(t, err)
	assert.Len(t, got.Series, maxSeries*3)
	assert.False(t, got.Truncated)
}
