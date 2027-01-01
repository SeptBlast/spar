package core

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	authnv1 "k8s.io/api/authentication/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/metrics"
)

const (
	// metricsNone is the resolved mode of a cluster without a usable source.
	metricsNone = "none"
	// originConfigured and originDetected say where the source came from.
	originConfigured = "configured"
	originDetected   = "detected"

	// maxSecretBytes bounds a metrics password or token.
	maxSecretBytes = 16 << 10

	metricsOffProblem       = "Metrics are turned off for this cluster"
	noPrometheusProblem     = "No Prometheus found"
	severalProblem          = "Several Prometheus services found; choose one in Settings"
	listServicesProblem     = "No permission to list Services; set the source in Settings"
	noPasswordProblem       = "No password saved; enter it in Settings"
	noTokenProblem          = "No token saved; enter it in Settings"                        //nolint:gosec // a message, not a credential
	secretNeedsSourceReason = "save a direct URL with basic or bearer authentication first" //nolint:gosec // a message
)

// MetricsSourceStatus is a cluster's metrics source as resolved: Mode is
// "service", "url" or "none", and Origin "configured" or "detected". Endpoint
// is "namespace/service:port" or the URL's host. Problem says why there is no
// source or why it does not answer. It never holds the secret.
type MetricsSourceStatus struct {
	Mode      string `json:"mode"`
	Origin    string `json:"origin"`
	Endpoint  string `json:"endpoint"`
	Tenant    bool   `json:"tenant"`
	SecretSet bool   `json:"secretSet"`
	// DCGM reports a DCGM exporter's series in the source.
	DCGM       bool     `json:"dcgm"`
	Candidates []string `json:"candidates,omitempty"`
	Problem    string   `json:"problem,omitempty"`
}

// metricsSource is one connection's resolved source. It is resolved once: a
// detection result is kept for the life of the connection, unless the settings
// or the secret change.
type metricsSource struct {
	conn *cluster.Conn
	src  config.MetricsSource

	mu   sync.Mutex // held while resolving
	done bool
	// absent is a detection that found nothing, or was refused, at the time
	// at; it is trusted for metricsAbsentTTL, like metricsServed's.
	absent bool
	at     time.Time
	client metrics.Client
	status MetricsSourceStatus

	// dcgm says the source holds DCGM series; addresses names the cluster's
	// nodes by their names and internal addresses, which GPU series are
	// matched against.
	dcgm      flight[bool]
	addresses flight[map[string]string]
	// gpuLabels are the labels of the GPU series of a chart's range, one read
	// for the panels of a node, guarded by nodesMu.
	gpuLabels map[time.Duration]*flight[[]metrics.Series]

	// nodes is what node charts have learnt, by node name.
	nodesMu sync.Mutex
	nodes   map[string]*nodeSeries
}

// resolvedMetrics returns the client of a connected cluster's metrics source,
// resolving it on the connection's first use, and the source, where what is
// learnt through it is kept. The client is nil when there is no source; the
// status's Problem says why.
func (c *Core) resolvedMetrics(ctx context.Context, clusterID string) (metrics.Client, MetricsSourceStatus, *metricsSource, error) {
	conn, err := c.conn(ctx, clusterID)
	if err != nil {
		return nil, MetricsSourceStatus{}, nil, err
	}
	src := c.tags(clusterID).MetricsSource()
	c.metricsMu.Lock()
	m := c.metricsSources[clusterID]
	if m == nil || m.conn != conn || m.src != src {
		m = &metricsSource{conn: conn, src: src}
		if c.metricsSources == nil {
			c.metricsSources = map[string]*metricsSource{}
		}
		c.metricsSources[clusterID] = m
	}
	c.metricsMu.Unlock()

	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.done || m.absent && time.Since(m.at) >= metricsAbsentTTL {
		client, st, err := c.resolveMetrics(ctx, clusterID, conn, src, "")
		if err != nil {
			return nil, MetricsSourceStatus{}, nil, err
		}
		m.client, m.status, m.done = client, st, true
		m.absent = st.Origin == originDetected && st.Mode == metricsNone && len(st.Candidates) == 0
		m.at = time.Now()
	}
	st := m.status
	st.Candidates = slices.Clone(st.Candidates)
	return m.client, st, m, nil
}

// resolveMetrics turns src into a client. secret, when not empty, is used for
// a direct URL instead of the saved one. conn may be nil for the url and off
// modes, which need no cluster.
func (c *Core) resolveMetrics(ctx context.Context, clusterID string, conn *cluster.Conn, src config.MetricsSource, secret string) (metrics.Client, MetricsSourceStatus, error) {
	st := MetricsSourceStatus{Mode: metricsNone, Origin: originConfigured}
	if err := metrics.Validate(src); err != nil {
		return nil, st, err
	}
	switch src.Mode {
	case metrics.ModeOff:
		st.Problem = metricsOffProblem
		return nil, st, nil
	case metrics.ModeURL:
		return c.urlMetrics(clusterID, src, secret)
	case "", metrics.ModeAuto:
		st.Origin = originDetected
		found, searched, err := metrics.Detect(ctx, conn.Kube, c.defaultNamespace(clusterID))
		switch {
		case apierrors.IsForbidden(err):
			st.Problem = listServicesProblem
			return nil, st, nil
		case err != nil:
			return nil, st, c.apiError(clusterID, conn, err)
		case len(found) == 0:
			st.Problem = noPrometheusProblem
			if searched != nil {
				st.Problem += " in namespace " + strings.Join(searched, ", ")
			}
			return nil, st, nil
		case len(found) > 1:
			for _, f := range found {
				st.Candidates = append(st.Candidates, serviceEndpoint(f))
			}
			st.Problem = severalProblem
			return nil, st, nil
		}
		found[0].Tenant = src.Tenant
		src = found[0]
	}
	st.Mode, st.Endpoint, st.Tenant = metrics.ModeService, serviceEndpoint(src), src.Tenant != ""
	client, err := metrics.NewService(conn.REST, src)
	if err != nil {
		return nil, st, err
	}
	return proxiedMetrics{client, c, clusterID, conn}, st, nil
}

func (c *Core) urlMetrics(clusterID string, src config.MetricsSource, secret string) (metrics.Client, MetricsSourceStatus, error) {
	st := MetricsSourceStatus{Mode: metrics.ModeURL, Origin: originConfigured, Tenant: src.Tenant != ""}
	if u, err := url.Parse(src.URL); err == nil {
		st.Endpoint = u.Host
	}
	if src.Auth == metrics.AuthBasic || src.Auth == metrics.AuthBearer {
		value, err := c.secrets.Get(clusterID)
		if err != nil {
			return nil, st, apierr.New(apierr.Internal, "read the saved secret: %v", err)
		}
		// A secret is saved with the origin it is for: a changed URL, which
		// the UI can set, never receives it.
		origin, saved, _ := strings.Cut(value, "\n")
		st.SecretSet = origin == metrics.Origin(src.URL) && saved != ""
		if secret == "" && st.SecretSet {
			secret = saved
		}
		if secret == "" {
			st.Problem = noTokenProblem
			if src.Auth == metrics.AuthBasic {
				st.Problem = noPasswordProblem
			}
			return nil, st, nil
		}
	}
	client, err := metrics.NewURL(src, secret)
	if err != nil {
		return nil, st, err
	}
	return client, st, nil
}

func serviceEndpoint(src config.MetricsSource) string {
	return src.Namespace + "/" + src.Service + ":" + src.Port
}

// defaultNamespace is the namespaces detection asks in when the user may not
// list Services cluster-wide: the context's, if it names one.
func (c *Core) defaultNamespace(clusterID string) []string {
	for _, info := range c.clusters.List() {
		if info.ID == clusterID && info.DefaultNamespace != "" {
			return []string{info.DefaultNamespace}
		}
	}
	return nil
}

// metricsReviewTTL is how long an accepted credential stands, so that panels
// polling a proxied service that answers 401 do not ask on every query.
const metricsReviewTTL = time.Minute

// metricsReview is when conn's credential was last accepted.
type metricsReview struct {
	conn *cluster.Conn
	at   time.Time
}

// refusedCredential says who refused a proxied query answered with an API
// server's 401, which the proxied service can forge: a direct call tells
// whether the user's credential is what was refused. Only an accepted one is
// remembered.
func (c *Core) refusedCredential(ctx context.Context, id string, conn *cluster.Conn) error {
	refused := apierr.New(apierr.Forbidden, "Prometheus rejected the credentials")
	c.metricsMu.Lock()
	seen := c.metricsReviews[id]
	c.metricsMu.Unlock()
	if seen.conn == conn && time.Since(seen.at) < metricsReviewTTL {
		return refused
	}
	_, err := conn.Kube.AuthenticationV1().SelfSubjectReviews().Create(ctx, &authnv1.SelfSubjectReview{}, metav1.CreateOptions{})
	switch {
	// A 403 or 404 also come after authentication.
	case err == nil || apierrors.IsForbidden(err) || apierrors.IsNotFound(err):
	case authFailure(err, conn.ExecAuth):
		return c.apiError(id, conn, err)
	default:
		return apierr.New(apierr.Forbidden, "Could not confirm who refused the request")
	}
	c.metricsMu.Lock()
	if c.metricsReviews == nil {
		c.metricsReviews = map[string]metricsReview{}
	}
	c.metricsReviews[id] = metricsReview{conn: conn, at: time.Now()}
	c.metricsMu.Unlock()
	return refused
}

// proxiedMetrics is a client that goes through the API server, so it can fail
// on the user's own credential: a failing credential plugin expires the
// cluster, as on any direct call. What Prometheus refuses is Forbidden and
// leaves the cluster as it is.
type proxiedMetrics struct {
	client metrics.Client
	core   *Core
	id     string
	conn   *cluster.Conn
}

func (p proxiedMetrics) Query(ctx context.Context, promql string, at time.Time) (metrics.Result, error) {
	r, err := p.client.Query(ctx, promql, at)
	return r, p.check(ctx, err)
}

func (p proxiedMetrics) QueryRange(ctx context.Context, promql string, start, end time.Time, step time.Duration) (metrics.Result, error) {
	r, err := p.client.QueryRange(ctx, promql, start, end, step)
	return r, p.check(ctx, err)
}

func (p proxiedMetrics) Instant(ctx context.Context, promql string) (metrics.Result, error) {
	r, err := p.client.Instant(ctx, promql)
	return r, p.check(ctx, err)
}

func (p proxiedMetrics) check(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, metrics.ErrAPIServerUnauthorized) {
		return p.core.refusedCredential(ctx, p.id, p.conn)
	}
	return p.core.apiError(p.id, p.conn, err)
}

// probeMetrics asks the source for a constant and records in st why it does
// not answer, or else whether it holds DCGM series. Only an expired cluster
// credential is an error.
func probeMetrics(ctx context.Context, client metrics.Client, st MetricsSourceStatus, dcgm *flight[bool]) (MetricsSourceStatus, error) {
	if client == nil {
		return st, nil
	}
	if _, err := client.Query(ctx, "vector(1)", time.Time{}); err != nil {
		ae := apierr.As(err)
		if ae.Code == apierr.AuthExpired {
			return MetricsSourceStatus{}, ae
		}
		st.Problem = ae.Message
		return st, nil
	}
	// A source that answers but refuses this is still a source.
	found, err := detectDCGM(ctx, client, dcgm)
	if ae := apierr.As(err); err != nil && ae.Code == apierr.AuthExpired {
		return MetricsSourceStatus{}, ae
	}
	st.DCGM = found
	return st, nil
}

// MetricsSource resolves a cluster's metrics source and probes it. On a
// cluster that is not connected, a source that does not need it (a direct URL,
// or off) is described without being contacted. It is a read and never dials.
func (c *Core) MetricsSource(ctx context.Context, clusterID string) (MetricsSourceStatus, error) {
	if !c.clusters.Has(clusterID) {
		return MetricsSourceStatus{}, apierr.New(apierr.NotFound, "cluster %q not found", clusterID)
	}
	src := c.tags(clusterID).MetricsSource()
	if _, ok := c.clusters.Get(clusterID); !ok && (src.Mode == metrics.ModeURL || src.Mode == metrics.ModeOff) {
		_, st, err := c.resolveMetrics(ctx, clusterID, nil, src, "")
		return st, err
	}
	client, st, source, err := c.resolvedMetrics(ctx, clusterID)
	if err != nil {
		return MetricsSourceStatus{}, err
	}
	return probeMetrics(ctx, client, st, &source.dcgm)
}

// TestMetricsSource resolves and probes unsaved settings. secret, when not
// empty, is used but not stored; otherwise the saved one is, if it was saved
// for the same origin. A direct URL needs no connected cluster.
func (c *Core) TestMetricsSource(ctx context.Context, clusterID string, src config.MetricsSource, secret string) (MetricsSourceStatus, error) {
	if !c.clusters.Has(clusterID) {
		return MetricsSourceStatus{}, apierr.New(apierr.NotFound, "cluster %q not found", clusterID)
	}
	secret, err := cleanSecret(secret)
	if err != nil {
		return MetricsSourceStatus{}, err
	}
	var conn *cluster.Conn
	if src.Mode != metrics.ModeURL && src.Mode != metrics.ModeOff {
		if conn, err = c.conn(ctx, clusterID); err != nil {
			return MetricsSourceStatus{}, err
		}
	}
	client, st, err := c.resolveMetrics(ctx, clusterID, conn, src, secret)
	if err != nil {
		return MetricsSourceStatus{}, err
	}
	// Unsaved settings: nothing is remembered about them.
	return probeMetrics(ctx, client, st, &flight[bool]{})
}

// MetricsSecretTarget is the cluster a secret was typed for, as the user saw
// it: the kubeconfig file, the context name in it and its direct URL, of which
// only the origin is compared. A cluster ID alone may name another context by
// the time it arrives.
type MetricsSecretTarget struct {
	File    string `json:"file"`
	Context string `json:"context"`
	Origin  string `json:"origin"`
}

func errClusterChanged() error {
	return apierr.New(apierr.Conflict, "The cluster changed: enter the password or token again")
}

// errURLChanged: the context still matches, the saved URL does not. The UI
// tells the two conflicts apart by this message.
func errURLChanged() error {
	return apierr.New(apierr.Conflict, "The URL changed: enter the password or token again")
}

// SetMetricsSecret saves in the Keychain the password or token of the
// cluster's direct URL, or deletes it when secret is empty, if the cluster is
// still the one expect describes (else Conflict). It changes only local state,
// so read-only clusters allow it. The audit log never has the value.
func (c *Core) SetMetricsSecret(_ context.Context, clusterID, secret string, expect MetricsSecretTarget) (err error) {
	// saveMu: the URL the secret is bound to must not change under it.
	c.saveMu.Lock()
	defer c.saveMu.Unlock()
	value, invalid := cleanSecret(secret)
	detail := "saved"
	if invalid == nil && value == "" {
		detail = "deleted"
	}
	defer func() {
		c.recordEntry(audit.Entry{Cluster: clusterID, Verb: "set-metrics-secret", Detail: detail}, err)
	}()
	all := c.clusters.List()
	at := slices.IndexFunc(all, func(i cluster.Info) bool { return i.ID == clusterID })
	if at < 0 {
		return apierr.New(apierr.NotFound, "cluster %q not found", clusterID)
	}
	if invalid != nil {
		return invalid
	}
	// One snapshot, taken under the manager lock. The stored secret carries its
	// origin, so a move of the ID after this cannot send it anywhere else.
	src := all[at].Tags.MetricsSource()
	if all[at].File != expect.File || all[at].Name != expect.Context {
		return errClusterChanged()
	}
	if value != "" {
		if src.Mode != metrics.ModeURL || src.Auth != metrics.AuthBasic && src.Auth != metrics.AuthBearer {
			return apierr.New(apierr.Invalid, secretNeedsSourceReason)
		}
		if err := metrics.Validate(src); err != nil {
			return err
		}
	}
	if src.Mode != metrics.ModeURL || metrics.Origin(src.URL) != metrics.Origin(expect.Origin) {
		return errURLChanged()
	}
	if value != "" {
		value = metrics.Origin(src.URL) + "\n" + value
	}
	if err := c.secrets.Set(clusterID, value); err != nil {
		return apierr.New(apierr.Internal, "store the secret: %v", err)
	}
	c.metricsMu.Lock()
	delete(c.metricsSources, clusterID)
	c.metricsMu.Unlock()
	return nil
}

// cleanSecret drops the line end a pasted secret may carry, takes a blank one
// as none and refuses what
// cannot be sent in a header. Its errors never quote the value.
func cleanSecret(s string) (string, error) {
	s = strings.TrimRight(s, "\r\n")
	if strings.TrimSpace(s) == "" {
		return "", nil
	}
	if len(s) > maxSecretBytes || strings.ContainsFunc(s, unicode.IsControl) {
		return "", apierr.New(apierr.Invalid, "the secret must be one line of at most 16 KiB")
	}
	return s, nil
}

// validMetricsChange refuses a changed metrics source Spar will not use.
func validMetricsChange(prev, next config.ClusterTags) error {
	if src := next.MetricsSource(); src != prev.MetricsSource() {
		return metrics.Validate(src)
	}
	return nil
}
