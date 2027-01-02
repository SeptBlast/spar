package core

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"helm.sh/helm/v4/pkg/action"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/utils/clock"

	"github.com/SeptBlast/spar/internal/ai"
	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/applog"
	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/buildinfo"
	"github.com/SeptBlast/spar/internal/cache"
	"github.com/SeptBlast/spar/internal/cloud"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/forward"
	"github.com/SeptBlast/spar/internal/helm"
	"github.com/SeptBlast/spar/internal/metrics"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/stream"
)

// Lock order (outermost first):
//
//	clusterTypes.loadMu -> cache.Manager.mu -> cluster.Manager.mu
//
// cache.Manager calls its conns func while holding its own mutex, so that
// func must only use the non-blocking cluster.Manager.Get, never Connect.
// cluster.Manager runs its OnDisconnect hooks (which call the hub and the
// cache) only after releasing cluster.Manager.mu, so the order above is never
// inverted. Core.typesMu is a leaf: nothing is called on the cache, hub or cluster
// manager while it is held. Cluster tags and the hotbar live in the cluster
// manager (Tags/SetTags, Hotbar/SetHotbar, under cluster.Manager.mu); Core
// keeps no config of its own.

// Deps are the collaborators of a Core.
type Deps struct {
	Config    *config.Config
	ConfigDir string
	Clusters  *cluster.Manager
	Cache     *cache.Manager
	// Hub, when nil, is built over Cache with the Core's cached column
	// source. Leave it nil outside tests so the hub shares that cache.
	Hub      *stream.Hub
	Sessions *ops.Registry
	Audit    audit.Logger
	Emit     event.Emitter
	// Confirm shows a native dialog, outside the webview, and reports the
	// user's approval. Nil denies every guarded action.
	Confirm func(title, message string) bool
	// ConfigError, when set, says why config.yaml was not loaded.
	ConfigError string
	// Secrets keeps metrics credentials; nil means the macOS Keychain.
	Secrets metrics.SecretStore
	// AIKeys keeps AI provider keys; nil means the macOS Keychain.
	AIKeys ai.KeyStore
}

type (
	logsFunc func(ctx context.Context, kube kubernetes.Interface, req ops.LogsRequest, emitLines func([]string), opts ops.LogOptions) error
	execFunc func(ctx context.Context, cfg *rest.Config, kube kubernetes.Interface, req ops.ExecRequest, s *ops.Session, out func([]byte)) error

	multiLogsFunc func(ctx context.Context, kube kubernetes.Interface, req ops.MultiLogsRequest, selector string, emit func(ops.MultiLog), opts ops.MultiOptions) error

	helmConfigFunc func(conn *cluster.Conn, namespace string, gate *helm.Gate) (*action.Configuration, error)
)

// Core implements API.
type Core struct {
	dir      string
	clusters *cluster.Manager
	cache    *cache.Manager
	hub      *stream.Hub
	sessions *ops.Registry
	audit    audit.Logger
	emit     event.Emitter
	user     string

	confirmFn func(title, message string) bool
	// configError is Deps.ConfigError until settings are saved.
	configError atomic.Pointer[string]

	// page counts the UI's pages. pageMu makes registering a session of one
	// page and closing those of earlier pages exclude each other.
	pageMu sync.RWMutex
	page   uint64

	// ctx scopes sessions to the Core's lifetime rather than a UI call.
	ctx    context.Context
	cancel context.CancelFunc

	logsFn        logsFunc
	execFn        execFunc
	multiLogsFn   multiLogsFunc
	attachFn      execFunc
	forwardDialFn forwardDialFunc
	// nodeStats reads a kubelet's stats; tests replace it.
	nodeStats nodeStatsFunc
	// statsRejected maps a cluster id to the *cluster.Conn on which a kubelet
	// stats read was unauthorized; stats are not read again on it.
	statsRejected sync.Map
	forwards      *forward.Manager
	savedForwards *forward.Store
	// forwardClock times port-forward outages; tests replace it.
	forwardClock clock.PassiveClock
	// helmStore holds the chart repositories and caches; helmConfig builds
	// Helm over a connection, and tests replace it.
	helmStore  *helm.Store
	helmConfig helmConfigFunc
	// shellPoll and shellStartTimeout pace the wait for a debug container
	// or node shell to run; tests shorten them.
	shellPoll         time.Duration
	shellStartTimeout time.Duration
	// shellMu (a leaf) guards liveShells, the node shell pods this process
	// has open, which orphan cleanup must leave alone; pendingShells, those
	// still to delete; and cleanups, the running orphan cleanups.
	shellMu       sync.Mutex
	liveShells    map[string]bool
	pendingShells map[pendingShell]*shellRemoval
	cleanups      map[string]context.CancelFunc
	// shellRetry is shellRetryDelays; tests shorten it.
	shellRetry []time.Duration

	// instanceMu (a leaf) guards this process's id and its held lock file.
	instanceMu   sync.Mutex
	instance     string
	instanceLock *os.File
	// probeMu (a leaf) serialises instanceGone.
	probeMu sync.Mutex
	// drainRetryDelay is drainRetryDelay; tests shorten it.
	drainRetryDelay time.Duration

	// afterCRDAcquire, when set, runs in watchCRDs between Acquire and
	// keeping the handle (tests only).
	afterCRDAcquire func()

	typesMu sync.Mutex
	types   map[string]*clusterTypes

	// saveMu serialises SaveSettings, SetClusterTags and WriteKubeconfig's
	// guard carry-over so the read of the previous config, the user's confirmation, the persisted write and
	// SetSources apply as one step. Held across dialogs, never taken by a
	// disconnect hook.
	saveMu sync.Mutex

	// metricsMu (a leaf) guards metricsAPI, the per-connection
	// metrics.k8s.io discovery result, and metricsSources, the resolved
	// Prometheus sources by cluster.
	metricsMu      sync.Mutex
	metricsAPI     map[metricsProbeKey]metricsProbe
	metricsSources map[string]*metricsSource
	// metricsReviews, also under metricsMu, is the last accepted credential
	// check behind a proxied 401, by cluster.
	metricsReviews map[string]metricsReview
	// secrets keeps the credentials of direct metrics URLs.
	secrets metrics.SecretStore
	// aiKeys keeps the API keys of AI providers, and newAI builds them; tests
	// replace it.
	aiKeys ai.KeyStore
	newAI  func(config.AIProvider, string) (ai.Provider, error)
	// aiGatherTimeout and aiLogTimeout are the consts; tests shorten them.
	aiGatherTimeout, aiLogTimeout time.Duration
	// aiMu (a leaf) guards the AI threads, their ids oldest first, the requests
	// previewed and not yet sent, the running previews by cancel token, and the tokens
	// cancelled before their preview registered. aiLogMu serialises the content log.
	aiMu        sync.Mutex
	aiThreads   map[string]*aiThread
	aiThreadIDs []string
	aiPreviews  map[string]*aiPrepared
	aiCancels   map[string]context.CancelFunc
	aiCancelled map[string]time.Time
	aiLogMu     sync.Mutex

	shutdownOnce sync.Once
	// stopping is set once Shutdown begins: nothing new is written.
	stopping atomic.Bool
	// recoveryMu (a leaf) guards recoveries, the running automatic Helm
	// rollbacks by session.
	recoveryMu sync.Mutex
	recoveries map[string]helmRecovery
	// schemaMu (a leaf) guards schemas, the parsed OpenAPI documents by
	// cluster and path.
	schemaMu sync.Mutex
	schemas  map[string]cachedSchema

	// cloud runs the cloud CLIs. cloudMu (a leaf) guards cloudRuns, the
	// cancellable runs by caller id, and cloudFound, what was discovered and
	// may be added.
	cloud      *cloud.Client
	cloudMu    sync.Mutex
	cloudRuns  map[string]context.CancelFunc
	cloudFound map[string]cloud.Cluster
}

var _ API = (*Core)(nil)

// New wires a Core over deps.
func New(deps Deps) *Core {
	emit := deps.Emit
	if emit == nil {
		emit = func(event.Event) {}
	}
	c := &Core{
		dir:       deps.ConfigDir,
		clusters:  deps.Clusters,
		cache:     deps.Cache,
		sessions:  deps.Sessions,
		audit:     deps.Audit,
		emit:      emit,
		user:      audit.CurrentUser(),
		types:     map[string]*clusterTypes{},
		logsFn:    ops.StreamLogs,
		execFn:    ops.Exec,
		nodeStats: kubeletStats,

		multiLogsFn:       ops.StreamMultiLogs,
		attachFn:          ops.Attach,
		shellPoll:         shellPoll,
		shellStartTimeout: shellStartTimeout,
		liveShells:        map[string]bool{},
		pendingShells:     map[pendingShell]*shellRemoval{},
		cleanups:          map[string]context.CancelFunc{},
		shellRetry:        shellRetryDelays,
		forwardDialFn:     forward.Dial,
		savedForwards:     forward.NewStore(deps.ConfigDir),
		forwardClock:      clock.RealClock{},
		drainRetryDelay:   drainRetryDelay,
		confirmFn:         deps.Confirm,
		helmStore:         helm.NewStore(filepath.Join(deps.ConfigDir, "helm")),
		helmConfig:        helmActionConfig,
		recoveries:        map[string]helmRecovery{},
		schemas:           map[string]cachedSchema{},
		cloud:             &cloud.Client{},
		cloudRuns:         map[string]context.CancelFunc{},
		cloudFound:        map[string]cloud.Cluster{},
		secrets:           deps.Secrets,
		aiKeys:            deps.AIKeys,
		newAI:             ai.New,
		aiThreads:         map[string]*aiThread{},
		aiPreviews:        map[string]*aiPrepared{},
		aiCancels:         map[string]context.CancelFunc{},
		aiCancelled:       map[string]time.Time{},
	}
	c.aiGatherTimeout, c.aiLogTimeout = aiGatherTimeout, aiLogTimeout
	if c.aiKeys == nil {
		c.aiKeys = ai.NewKeychain()
	}
	if c.secrets == nil {
		c.secrets = metrics.NewKeychain()
	}
	if deps.ConfigError != "" {
		c.configError.Store(&deps.ConfigError)
	}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	c.forwards = forward.NewManager(func(f forward.Forward) {
		emit(event.Event{Type: "port-forward", Forward: f})
	}, forward.Options{})
	if c.sessions == nil {
		c.sessions = ops.NewRegistry(emit)
	}
	c.hub = deps.Hub
	if c.hub == nil {
		c.hub = stream.NewHub(c.cache, c.columnSource, c.kubeSource, emit, stream.HubOptions{})
	}
	// The cluster manager drops a connection whose credentials expire, whose
	// kubeconfig entry is replaced or removed, or that is re-dialled; tell the hub (terminal error
	// event), the cache (stop informers) and the sessions.
	// Registered here, so no manager lock is held when they run.
	c.clusters.OnDisconnect(c.dropCluster)
	c.clusters.OnConnect(c.flushPendingShells)
	return c
}

// dropCluster is the cluster manager's disconnect hook.
func (c *Core) dropCluster(id string, conn *cluster.Conn) {
	c.stopRecovery("", id)
	reason := apierr.New(apierr.Unreachable, "the connection to cluster %q was replaced or removed", id)
	for _, info := range c.clusters.List() {
		switch {
		case info.ID != id:
		case info.State == cluster.AuthExpired:
			reason = apierr.New(apierr.AuthExpired, "credentials for cluster %q expired; reconnect to continue", id)
		case info.State == cluster.Unreachable:
			reason = apierr.New(apierr.Unreachable, "cluster %q is unreachable; reconnect to continue", id)
		}
	}
	c.stopCleanup(id)
	c.sessions.CloseCluster(id)
	c.stopConnForwards(id, conn, reason.Message)
	c.hub.DropCluster(id, conn, reason)
	c.cache.StopCluster(id, conn)
	c.releaseCRDWatchesFor(id, conn)
	c.forgetMetrics(id)
	c.forgetSchemas(id)
}

// kubeSource is the hub's non-blocking typed-client lookup.
func (c *Core) kubeSource(id string) (kubernetes.Interface, bool) {
	conn, ok := c.clusters.Get(id)
	if !ok || conn == nil {
		return nil, false
	}
	return conn.Kube, true
}

// conn returns the live connection for id. It never dials: Spar contacts a
// cluster (and runs its credential plugin) only on an explicit user action,
// and ConnectCluster is the only path that does. A cluster that is not
// connected is Unreachable "not connected", or NotFound when unknown.
func (c *Core) conn(_ context.Context, id string) (*cluster.Conn, error) {
	if conn, ok := c.clusters.Get(id); ok && conn != nil {
		return conn, nil
	}
	if !c.clusters.Has(id) {
		return nil, apierr.New(apierr.NotFound, "cluster %q not found", id)
	}
	return nil, apierr.New(apierr.Unreachable, "cluster %q is not connected; connect it first", id)
}

func (c *Core) tags(id string) config.ClusterTags {
	return c.clusters.Tags(id)
}

// ListClusters returns every known cluster.
func (c *Core) ListClusters(_ context.Context) ([]cluster.Info, error) {
	return c.clusters.List(), nil
}

// ConnectCluster connects to id. It is the only call that dials a cluster.
func (c *Core) ConnectCluster(ctx context.Context, id string) (err error) {
	defer func() { c.record("connect", stream.ObjectRef{Cluster: id}, err) }()
	conn, err := c.clusters.Connect(ctx, id)
	if err != nil {
		return wrap(err)
	}
	// Node shell pods this install could not delete (a crash, a lost
	// connection) are removed now that the user has connected again.
	c.startCleanup(id, conn)
	return nil
}

// DisconnectCluster ends a cluster's connection at the user's request: its
// table and object subscriptions end with an unreachable "disconnected"
// error, its informers and CRD watches stop at once (no grace period), its
// metrics probe is forgotten, its log and shell sessions are closed and its
// port-forwards stopped. It never dials; reconnecting is ConnectCluster.
func (c *Core) DisconnectCluster(_ context.Context, id string) (err error) {
	defer func() { c.record("disconnect", stream.ObjectRef{Cluster: id}, err) }()
	conn, found := c.clusters.Disconnect(id)
	if !found {
		return apierr.New(apierr.NotFound, "cluster %q not found", id)
	}
	c.stopCleanup(id)
	c.sessions.CloseCluster(id)
	c.stopRecovery("", id)
	c.stopForwards(id, fmt.Sprintf("cluster %q was disconnected", id))
	if conn != nil {
		c.hub.DropCluster(id, conn, apierr.New(apierr.Unreachable, "cluster %q was disconnected; connect to continue", id))
		c.cache.StopCluster(id, conn)
		c.releaseCRDWatchesFor(id, conn)
		c.forgetMetrics(id)
	}
	return nil
}

// SetClusterTags records and persists the guard tags of a cluster, then
// emits its updated cluster-state. The cluster manager owns the tags and
// serialises every read and write under its own lock. Clearing readOnly or
// production, or enabling the node shell, needs the user's confirmation;
// setting readOnly closes the cluster's shells.
func (c *Core) SetClusterTags(_ context.Context, id string, tags config.ClusterTags) (err error) {
	c.saveMu.Lock()
	defer c.saveMu.Unlock()
	// The context the change is for, taken before any dialog: its ID can name
	// another by the time the user answers.
	bound, known := c.clusters.Bound(id)
	prev := bound.Unbound()
	tags.File, tags.Context = bound.File, bound.Context
	defer func() {
		c.recordEntry(audit.Entry{Cluster: id, Verb: "set-tags", Detail: tagChange(prev, tags)}, err)
	}()
	if !known {
		return apierr.New(apierr.NotFound, "cluster %q not found", id)
	}
	if err := validMetricsChange(prev, tags); err != nil {
		return err
	}
	if err := validAIPolicyChange(prev, tags); err != nil {
		return err
	}
	// Unchanged prices, even hand-edited bad ones, must not block a guard.
	if !tags.Costs.Equal(prev.Costs) {
		if err := validClusterCosts(id, tags.Costs); err != nil {
			return err
		}
	}
	if clearsGuard(prev, tags) {
		if err := c.confirm("Remove cluster protection?",
			fmt.Sprintf("Cluster %q: %s", id, tagChange(prev, tags))); err != nil {
			return err
		}
	}
	if enablesNodeShell(prev, tags) {
		if err := c.confirm("Enable node shell?",
			fmt.Sprintf("Cluster %q: %s\n\n%s", id, tagChange(prev, tags), nodeShellWarning)); err != nil {
			return err
		}
	}
	info, found, err := c.clusters.SetTags(id, tags, func(cfg *config.Config) error { return cfg.Save(c.dir) })
	if !found {
		return apierr.New(apierr.NotFound, "cluster %q not found", id)
	}
	if err != nil {
		return apierr.As(err)
	}
	c.closeReadOnlyShells(id)
	c.emit(event.Event{Type: "cluster-state", Cluster: &info})
	return nil
}

// clearsGuard reports whether going from prev to next removes a guard.
func clearsGuard(prev, next config.ClusterTags) bool {
	return prev.ReadOnly && !next.ReadOnly || prev.Production && !next.Production ||
		config.AIStrictness(next.EffectiveAIPolicy()) < config.AIStrictness(prev.EffectiveAIPolicy())
}

// enablesNodeShell reports whether going from prev to next allows privileged
// node shells.
func enablesNodeShell(prev, next config.ClusterTags) bool {
	return !prev.NodeShell && next.NodeShell
}

// loggedURL is the URL part of an audit line about m, which may be settings
// about to be refused: a refused URL can hold a credential anywhere, so none
// of it is written. Other modes never have theirs validated.
func loggedURL(m config.MetricsSource) string {
	switch {
	case m.Mode != metrics.ModeURL:
		return ""
	case metrics.Validate(m) != nil:
		return ", url refused"
	}
	return fmt.Sprintf(", url %q", clip(applog.SafeRef(m.URL), maxLoggedSetting))
}

// maxLoggedSetting bounds a metrics setting in the audit log.
const maxLoggedSetting = 200

func tagChange(prev, next config.ClusterTags) string {
	s := fmt.Sprintf("readOnly %t->%t, production %t->%t", prev.ReadOnly, next.ReadOnly, prev.Production, next.Production)
	if prev.NodeShell != next.NodeShell {
		s += fmt.Sprintf(", nodeShell %t->%t", prev.NodeShell, next.NodeShell)
	}
	// The policy in force: untagging production changes it too.
	if old, cur := prev.EffectiveAIPolicy(), next.EffectiveAIPolicy(); old != cur {
		s += fmt.Sprintf(", aiPolicy %q->%q", old, cur)
	} else if prev.AIPolicy != next.AIPolicy {
		s += fmt.Sprintf(", aiPolicy set %q", clip(next.AIPolicy, maxLoggedSetting))
	}
	if m := next.MetricsSource(); m != prev.MetricsSource() {
		s += fmt.Sprintf(", metrics source changed (mode %q%s)", clip(cmp.Or(m.Mode, metrics.ModeAuto), maxLoggedSetting), loggedURL(m))
	}
	// Which block changed, never the prices themselves.
	switch {
	case prev.Costs.Equal(next.Costs):
	case prev.Costs == nil:
		s += ", prices default->own"
	case next.Costs == nil:
		s += ", prices own->default"
	default:
		s += ", prices changed"
	}
	return s
}

// closeReadOnlyShells ends the shells, debug terminals, node shells, drains,
// Helm actions and port-forwards of id if it is now read-only, and its node shells if they
// are no longer enabled. Log sessions only read and stay.
func (c *Core) closeReadOnlyShells(id string) {
	switch tags := c.tags(id); {
	case tags.ReadOnly:
		c.sessions.CloseCluster(id, ops.KindExec, "drain", helmSession, ops.KindDebug, ops.KindNodeShell)
		c.stopRecovery("", id)
		c.stopForwards(id, readOnlyMessage)
	case !tags.NodeShell:
		c.sessions.CloseCluster(id, ops.KindNodeShell)
	}
}

// FrontendReady is called by each new page of the UI. The log, shell, debug,
// node shell and Helm sessions of an earlier page (a webview reload) have no
// tab any more and are closed, and no automatic Helm undo goes on. Drains run
// on.
func (c *Core) FrontendReady(_ context.Context) error {
	c.pageMu.Lock()
	defer c.pageMu.Unlock()
	c.page++
	c.sessions.CloseKinds("logs", ops.KindExec, ops.KindDebug, ops.KindNodeShell, helmSession, aiSession)
	c.stopRecoveries()
	c.stopCloudRuns()
	c.stopAIPreviews()
	return nil
}

// GetHotbar returns the pinned cluster IDs in order. It may include IDs of
// clusters that no longer exist; the UI hides them.
func (c *Core) GetHotbar(_ context.Context) ([]string, error) {
	return c.clusters.Hotbar(), nil
}

// SetHotbar replaces and persists the pinned cluster IDs. Like
// SetClusterTags it goes through the cluster manager, which owns the config
// and serialises every read and write under its lock.
func (c *Core) SetHotbar(_ context.Context, ids []string) error {
	if err := c.clusters.SetHotbar(ids, func(cfg *config.Config) error { return cfg.Save(c.dir) }); err != nil {
		return apierr.As(err)
	}
	return nil
}

// Subscribe starts a table subscription. Across several clusters the column
// headers must be identical, since the hub takes them from the first one.
func (c *Core) Subscribe(ctx context.Context, q stream.Query) (string, error) {
	if err := validGVR(q.GVR); err != nil {
		return "", err
	}
	var first []string
	for i, id := range q.Clusters {
		if _, err := c.conn(ctx, id); err != nil {
			return "", err
		}
		ts, err := c.typesFor(ctx, id)
		if err != nil {
			return "", err
		}
		if len(q.Clusters) < 2 {
			break
		}
		rt, cols, err := c.columnsFromSet(id, ts, q.GVR)
		if err != nil {
			return "", err
		}
		sig := headerSignature(rt.Namespaced, cols)
		if i == 0 {
			first = sig
		} else if !slices.Equal(first, sig) {
			return "", apierr.New(apierr.Invalid, "column definitions differ across clusters for %s", q.GVR.Resource)
		}
	}
	id, err := c.hub.Subscribe(ctx, q)
	if err != nil && len(q.Clusters) == 1 {
		// The hub's access reviews are direct calls; with several clusters
		// the failing one is not known here.
		if conn, ok := c.clusters.Get(q.Clusters[0]); ok {
			return "", c.apiError(q.Clusters[0], conn, err)
		}
	}
	return id, wrap(err)
}

// SubscribeObject starts a detail subscription on one object.
func (c *Core) SubscribeObject(ctx context.Context, ref stream.ObjectRef) (string, error) {
	if err := validRef(ref); err != nil {
		return "", err
	}
	conn, err := c.conn(ctx, ref.Cluster)
	if err != nil {
		return "", err
	}
	id, err := c.hub.SubscribeObject(ctx, ref)
	if err != nil {
		return "", c.apiError(ref.Cluster, conn, err)
	}
	return id, nil
}

// Unsubscribe ends a subscription.
func (c *Core) Unsubscribe(_ context.Context, id string) error {
	return wrap(c.hub.Unsubscribe(id))
}

// Debug reports live resource counts.
func (c *Core) Debug(_ context.Context) (DebugInfo, error) {
	return DebugInfo{
		Version:         buildinfo.Version,
		ActiveInformers: c.cache.ActiveCount(),
		Subscriptions:   c.hub.Count(),
		Sessions:        c.sessions.Count(),
		Timings:         c.cache.Timings(),
	}, nil
}

// Shutdown closes every session (waiting at most timeout), then the hub, the
// informer cache and the cluster manager, in that order. Idempotent.
func (c *Core) Shutdown(timeout time.Duration) {
	c.shutdownOnce.Do(func() {
		c.stopping.Store(true)
		// Ports are freed and stops audited before anything is waited for.
		for _, f := range c.forwards.Close() {
			c.auditForwardStop(f)
		}
		done := make(chan struct{})
		go func() {
			c.sessions.CloseAll()
			// A credential plugin ignores contexts, hence the timeout.
			c.forwards.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(timeout):
			slog.Error("core: sessions and port-forwards did not end in time", "timeout", timeout)
		}
		c.releaseInstance()
		c.cancel()
		c.hub.Close()
		c.releaseCRDWatches()
		c.cache.Shutdown()
		c.clusters.Close()
	})
}

// auditEntry is an entry for verb on ref, without its outcome.
func auditEntry(verb string, ref stream.ObjectRef) audit.Entry {
	return audit.Entry{
		Cluster: ref.Cluster, Verb: verb,
		Group: ref.GVR.Group, Version: ref.GVR.Version, Resource: ref.GVR.Resource,
		Namespace: ref.Namespace, Name: ref.Name,
	}
}

// record writes an audit entry for verb on ref.
func (c *Core) record(verb string, ref stream.ObjectRef, err error) {
	c.recordEntry(auditEntry(verb, ref), err)
}

// recordEntry completes e with the time, user and outcome and writes it. A
// failed write is logged and never fails the user's action.
func (c *Core) recordEntry(e audit.Entry, err error) {
	if c.audit == nil {
		return
	}
	e.TS, e.User, e.AppVersion = time.Now().UTC(), c.user, buildinfo.Version
	outcome := "ok"
	if err != nil {
		outcome, e.Error = "error", auditError(err)
	}
	// A caller may name the outcome, as for a cancelled AI request.
	if e.Result == "" {
		e.Result = outcome
	}
	if aerr := c.audit.Record(e); aerr != nil {
		slog.Error("core: audit write failed", "verb", e.Verb, "cluster", e.Cluster, "name", e.Name, "err", aerr)
	}
}

// wrap converts err to *apierr.Error, keeping a nil error untyped-nil.
func wrap(err error) error {
	if err == nil {
		return nil
	}
	return apierr.As(err)
}
