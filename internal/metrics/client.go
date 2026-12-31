// Package metrics reads a cluster's Prometheus or Mimir query API, either
// through the API server's service proxy or at a direct URL, and finds that
// Prometheus. It stores nothing but, behind SecretStore, the credential of a
// direct URL (ADR 0010).
package metrics

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
)

// The limits of one query.
const (
	queryTimeout  = 15 * time.Second
	maxReplyBytes = 8 << 20
	maxSeries     = 50
	maxCABytes    = 1 << 20
)

const (
	tenantHeader = "X-Scope-OrgID"
	// unauthorizedHeader marks a reply that was a 401 before maskUnauthorized.
	unauthorizedHeader = "X-Spar-Unauthorized"
	maxStatusMessage   = 300
)

// ErrAPIServerUnauthorized is matched (errors.Is) by the error of a proxied
// query answered 401 with an API server Status. The body may be the proxied
// service's own, so the caller confirms with a direct call before believing
// the user's credential has expired.
var ErrAPIServerUnauthorized = errors.New("the API server answered unauthorized")

type apiServerUnauthorized struct{ err *apierr.Error }

func (e apiServerUnauthorized) Error() string { return e.err.Error() }
func (e apiServerUnauthorized) Unwrap() error { return e.err }
func (apiServerUnauthorized) Is(target error) bool {
	return target == ErrAPIServerUnauthorized
}

// Client queries one Prometheus. Its errors are *apierr.Error values; refused
// credentials are Forbidden, never AuthExpired.
type Client interface {
	Query(ctx context.Context, promql string, at time.Time) (Result, error)
	QueryRange(ctx context.Context, promql string, start, end time.Time, step time.Duration) (Result, error)
	// Instant is Query now, keeping every series: only the reply's size bounds it.
	Instant(ctx context.Context, promql string) (Result, error)
}

// Result is the series of one query. Truncated says some were dropped.
type Result struct {
	Series    []Series `json:"series"`
	Truncated bool     `json:"truncated"`
}

// Series is one labelled time series.
type Series struct {
	Labels map[string]string `json:"labels"`
	Points []Point           `json:"points"`
}

// Point is a sample at T (unix milliseconds); a nil V is a gap.
type Point struct {
	T int64    `json:"t"`
	V *float64 `json:"v"`
}

// UnmarshalJSON reads Prometheus's [seconds, "value"] pair. NaN and the
// infinities, which JSON cannot carry, become gaps.
func (p *Point) UnmarshalJSON(b []byte) error {
	var at float64
	var value string
	pair := []any{&at, &value}
	if err := json.Unmarshal(b, &pair); err != nil || len(pair) != 2 {
		return errors.New("not a sample")
	}
	v, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return errors.New("not a sample value")
	}
	p.T = int64(math.Round(at * 1000))
	if !math.IsNaN(v) && !math.IsInf(v, 0) {
		p.V = &v
	}
	return nil
}

type client struct {
	http    *http.Client
	base    *url.URL
	header  http.Header
	timeout time.Duration
	// proxied says the API server answers, and may explain its refusals.
	proxied bool
}

// NewService returns a client for the Service src names, reached through the
// API server of cfg with the user's kube credentials and no credentials of its
// own.
//
// A 401 from the proxy is shown to client-go as a 403: its exec and
// auth-provider transports would otherwise run the user's credential plugin
// again for a refusal that came from Prometheus (ADR 0008).
func NewService(cfg *rest.Config, src config.MetricsSource) (Client, error) {
	src.Mode = ModeService
	if err := Validate(src); err != nil {
		return nil, err
	}
	cfg = rest.CopyConfig(cfg)
	// Added before the credential transports are, so it sits inside them.
	cfg.Wrap(func(rt http.RoundTripper) http.RoundTripper { return maskUnauthorized{rt} })
	hc, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, apierr.New(apierr.Internal, "service proxy client: %v", err)
	}
	host, _, err := rest.DefaultServerURL(cfg.Host, "", schema.GroupVersion{}, rest.IsConfigTransportTLS(*cfg))
	if err != nil {
		return nil, apierr.New(apierr.Internal, "API server address: %v", err)
	}
	name := src.Service + ":" + src.Port
	if src.Scheme == "https" {
		name = "https:" + name
	}
	base := host.JoinPath("api/v1/namespaces", src.Namespace, "services", name, "proxy", src.PathPrefix)
	c := newClient(hc, base, src.Tenant)
	c.proxied = true
	return c, nil
}

type maskUnauthorized struct{ next http.RoundTripper }

func (m maskUnauthorized) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := m.next.RoundTrip(r)
	if err == nil {
		res.Header.Del(unauthorizedHeader)
		if res.StatusCode == http.StatusUnauthorized {
			res.StatusCode, res.Status = http.StatusForbidden, "403 Forbidden"
			res.Header.Set(unauthorizedHeader, "true")
		}
	}
	return res, err
}

// NewURL returns a client for the direct URL of src. secret is the password or
// bearer token its Auth calls for.
func NewURL(src config.MetricsSource, secret string) (Client, error) {
	src.Mode = ModeURL
	if err := Validate(src); err != nil {
		return nil, err
	}
	base, err := url.Parse(src.URL)
	if err != nil {
		return nil, apierr.New(apierr.Invalid, "not a Prometheus URL")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if src.CAFile != "" {
		pool, err := caPool(src.CAFile)
		if err != nil {
			return nil, err
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	c := newClient(&http.Client{Transport: transport}, base, src.Tenant)
	switch src.Auth {
	case AuthBasic:
		r := http.Request{Header: c.header}
		r.SetBasicAuth(src.Username, secret)
	case AuthBearer:
		c.header.Set("Authorization", "Bearer "+secret)
	}
	return c, nil
}

func newClient(hc *http.Client, base *url.URL, tenant string) *client {
	// A redirect would carry the credentials, or the user's kube token, to an
	// address nobody configured.
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	header := http.Header{}
	if tenant != "" {
		header.Set(tenantHeader, tenant)
	}
	return &client{http: hc, base: base, header: header, timeout: queryTimeout}
}

func caPool(path string) (*x509.CertPool, error) {
	resolved, err := resolveCAFile(path)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(resolved) //nolint:gosec // confined to the home directory by resolveCAFile
	if err != nil {
		return nil, apierr.New(apierr.Invalid, "read the CA file: %v", err)
	}
	defer func() { _ = f.Close() }()
	pem, err := io.ReadAll(io.LimitReader(f, maxCABytes))
	if err != nil {
		return nil, apierr.New(apierr.Invalid, "read the CA file: %v", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, apierr.New(apierr.Invalid, "the CA file holds no PEM certificate")
	}
	return pool, nil
}

// Query evaluates promql at the given time (zero: now).
func (c *client) Query(ctx context.Context, promql string, at time.Time) (Result, error) {
	v := url.Values{"query": {promql}}
	if !at.IsZero() {
		v.Set("time", seconds(at))
	}
	return c.get(ctx, "api/v1/query", v, maxSeries)
}

// Instant evaluates promql now and keeps every series.
func (c *client) Instant(ctx context.Context, promql string) (Result, error) {
	return c.get(ctx, "api/v1/query", url.Values{"query": {promql}}, math.MaxInt)
}

// QueryRange evaluates promql from start to end every step.
func (c *client) QueryRange(ctx context.Context, promql string, start, end time.Time, step time.Duration) (Result, error) {
	return c.get(ctx, "api/v1/query_range", url.Values{
		"query": {promql},
		"start": {seconds(start)},
		"end":   {seconds(end)},
		"step":  {strconv.FormatFloat(step.Seconds(), 'f', -1, 64)},
	}, maxSeries)
}

func seconds(t time.Time) string {
	return strconv.FormatFloat(float64(t.UnixMilli())/1000, 'f', -1, 64)
}

func (c *client) get(ctx context.Context, path string, params url.Values, limit int) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	u := c.base.JoinPath(path)
	u.RawQuery = params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Result{}, apierr.New(apierr.Internal, "build the Prometheus request: %v", err)
	}
	req.Header = c.header.Clone()
	res, err := c.http.Do(req)
	if err != nil {
		return Result{}, transportError(ctx, err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxReplyBytes+1))
	if err != nil {
		return Result{}, transportError(ctx, err)
	}
	if res.StatusCode != http.StatusOK {
		return Result{}, c.statusError(res, body)
	}
	if len(body) > maxReplyBytes {
		return Result{}, apierr.New(apierr.Invalid, "Prometheus returned too much data (over %d MiB)", maxReplyBytes>>20)
	}
	return parse(body, limit)
}

func transportError(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return apierr.New(apierr.Unreachable, "Prometheus timed out")
	}
	// The request URL in a url.Error is long and says nothing new.
	var failed *url.Error
	if errors.As(err, &failed) {
		err = failed.Err
	}
	return apierr.New(apierr.Unreachable, "cannot reach Prometheus: %v", err)
}

// statusError classifies a refused request. Reply bodies are not repeated:
// an endpoint may echo the credentials it was sent. The one exception is the
// API server's own Status, which explains a refused service proxy.
func (c *client) statusError(res *http.Response, body []byte) error {
	status := res.StatusCode
	switch {
	case status >= 400 && status < 500 && strings.Contains(string(body), "no org id"):
		return apierr.New(apierr.Forbidden, "Prometheus needs a tenant")
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		var k8s metav1.Status
		if !c.proxied || json.Unmarshal(body, &k8s) != nil || k8s.Kind != "Status" || k8s.APIVersion != "v1" {
			return apierr.New(apierr.Forbidden, "Prometheus rejected the credentials")
		}
		msg := k8s.Message
		if len(msg) > maxStatusMessage {
			msg = strings.ToValidUTF8(msg[:maxStatusMessage], "") + "..."
		}
		refused := apierr.New(apierr.Forbidden, "The API server refused the service proxy: %s", msg)
		if res.Header.Get(unauthorizedHeader) != "" {
			return apiServerUnauthorized{refused}
		}
		return refused
	case status == http.StatusNotFound:
		return apierr.New(apierr.NotFound, "No Prometheus API at this address (HTTP 404)")
	case status >= 300 && status < 400:
		return apierr.New(apierr.Invalid, "Prometheus redirected the request; configure its final address")
	case status == http.StatusTooManyRequests || status >= 500:
		return apierr.New(apierr.Unreachable, "Prometheus is unavailable (HTTP %d)", status)
	}
	return apierr.New(apierr.Invalid, "Prometheus refused the query (HTTP %d)", status)
}

func parse(body []byte, limit int) (Result, error) {
	var reply struct {
		Status string `json:"status"`
		Data   struct {
			ResultType string `json:"resultType"`
			Result     []struct {
				Metric map[string]string `json:"metric"`
				Value  *Point            `json:"value"`
				Values []Point           `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	bad := apierr.New(apierr.Internal, "The reply is not a Prometheus query result")
	if json.Unmarshal(body, &reply) != nil || reply.Status != "success" {
		return Result{}, bad
	}
	if t := reply.Data.ResultType; t != "vector" && t != "matrix" {
		return Result{}, bad
	}
	found := reply.Data.Result
	out := Result{Series: make([]Series, 0, min(len(found), limit)), Truncated: len(found) > limit}
	for _, s := range found[:min(len(found), limit)] {
		points := s.Values
		if s.Value != nil {
			points = []Point{*s.Value}
		}
		out.Series = append(out.Series, Series{Labels: s.Metric, Points: points})
	}
	return out, nil
}
