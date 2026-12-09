package core

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/cache"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/stream"
)

// Lock order (outermost first):
//
//	clusterTypes.loadMu -> cache.Manager.mu -> cluster.Manager.mu
//
// cache.Manager calls its conns func while holding its own mutex, so that
// func must only use the non-blocking cluster.Manager.Get, never Connect.
// cluster.Manager.MarkAuthExpired runs its OnDisconnect hooks (which call the
// hub and the cache) only after releasing cluster.Manager.mu, so the order
// above is never inverted. Core.typesMu is a leaf: nothing is called on the cache, hub or cluster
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
}

type (
	logsFunc func(ctx context.Context, kube kubernetes.Interface, req ops.LogsRequest, emitLines func([]string), opts ops.LogOptions) error
	execFunc func(ctx context.Context, cfg *rest.Config, kube kubernetes.Interface, req ops.ExecRequest, s *ops.Session, out func([]byte)) error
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

	// ctx scopes sessions to the Core's lifetime rather than a UI call.
	ctx    context.Context
	cancel context.CancelFunc

	logsFn logsFunc
	execFn execFunc

	// afterCRDAcquire, when set, runs in watchCRDs between Acquire and
	// keeping the handle (tests only).
	afterCRDAcquire func()

	typesMu sync.Mutex
	types   map[string]*clusterTypes

	forwards *ops.PortForwards

	// saveMu serialises SaveSettings so its read of the previous config,
	// the persisted write and SetSources apply as one step.
	saveMu sync.Mutex

	// metricsMu (a leaf) guards metricsAPI, the per-connection
	// metrics.k8s.io discovery result.
	metricsMu  sync.Mutex
	metricsAPI map[string]metricsProbe

	shutdownOnce sync.Once
}

var _ API = (*Core)(nil)

// New wires a Core over deps.
func New(deps Deps) *Core {
	emit := deps.Emit
	if emit == nil {
		emit = func(event.Event) {}
	}
	c := &Core{
		dir:      deps.ConfigDir,
		clusters: deps.Clusters,
		cache:    deps.Cache,
		sessions: deps.Sessions,
		audit:    deps.Audit,
		emit:     emit,
		user:     audit.CurrentUser(),
		types:    map[string]*clusterTypes{},
		logsFn:   ops.StreamLogs,
		execFn:   ops.Exec,
	}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	if c.sessions == nil {
		c.sessions = ops.NewRegistry(emit)
	}
	c.forwards = ops.NewPortForwards(func(f ops.PortForward) { emit(event.Event{Type: "port-forward", PortForward: &f}) })
	c.hub = deps.Hub
	if c.hub == nil {
		c.hub = stream.NewHub(c.cache, c.columnSource, c.kubeSource, emit, stream.HubOptions{})
	}
	// A cluster whose credentials expire is dropped by the cluster manager;
	// tell the hub (terminal error event) and the cache (stop informers).
	// Registered here, so no manager lock is held when they run.
	c.clusters.OnDisconnect(c.dropCluster)
	return c
}

// dropCluster is the cluster manager's disconnect hook.
func (c *Core) dropCluster(id string, conn *cluster.Conn) {
	c.hub.DropCluster(id, conn, apierr.New(apierr.AuthExpired, "credentials for cluster %q expired; reconnect to continue", id))
	c.cache.StopCluster(id, conn)
	c.releaseCRDWatchesFor(id, conn)
	c.forgetMetrics(id)
	c.forwards.StopCluster(id)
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
func (c *Core) ConnectCluster(ctx context.Context, id string) error {
	_, err := c.clusters.Connect(ctx, id)
	return wrap(err)
}

// DisconnectCluster ends a cluster's connection at the user's request: its
// table and object subscriptions end with an unreachable "disconnected"
// error, its informers and CRD watches stop at once (no grace period) and
// its metrics probe is forgotten. Open log and shell sessions are left to
// end on their own. It never dials; reconnecting is ConnectCluster.
func (c *Core) DisconnectCluster(_ context.Context, id string) error {
	conn, found := c.clusters.Disconnect(id)
	if !found {
		return apierr.New(apierr.NotFound, "cluster %q not found", id)
	}
	if conn != nil {
		c.hub.DropCluster(id, conn, apierr.New(apierr.Unreachable, "cluster %q was disconnected; connect to continue", id))
		c.cache.StopCluster(id, conn)
		c.releaseCRDWatchesFor(id, conn)
		c.forgetMetrics(id)
	}
	c.forwards.StopCluster(id)
	return nil
}

// SetClusterTags records and persists the guard tags of a cluster, then
// emits its updated cluster-state. The cluster manager owns the tags and
// serialises every read and write under its own lock.
func (c *Core) SetClusterTags(_ context.Context, id string, tags config.ClusterTags) error {
	info, found, err := c.clusters.SetTags(id, tags, func(cfg *config.Config) error { return cfg.Save(c.dir) })
	if !found {
		return apierr.New(apierr.NotFound, "cluster %q not found", id)
	}
	if err != nil {
		return apierr.As(err)
	}
	c.emit(event.Event{Type: "cluster-state", Cluster: &info})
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
	return id, wrap(err)
}

// SubscribeObject starts a detail subscription on one object.
func (c *Core) SubscribeObject(ctx context.Context, ref stream.ObjectRef) (string, error) {
	if _, err := c.conn(ctx, ref.Cluster); err != nil {
		return "", err
	}
	id, err := c.hub.SubscribeObject(ctx, ref)
	return id, wrap(err)
}

// Unsubscribe ends a subscription.
func (c *Core) Unsubscribe(_ context.Context, id string) error {
	return wrap(c.hub.Unsubscribe(id))
}

// Debug reports live resource counts.
func (c *Core) Debug(_ context.Context) (DebugInfo, error) {
	return DebugInfo{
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
		done := make(chan struct{})
		go func() {
			c.sessions.CloseAll()
			c.forwards.StopAll()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(timeout):
			slog.Error("core: sessions did not close in time", "timeout", timeout)
		}
		c.cancel()
		c.hub.Close()
		c.releaseCRDWatches()
		c.cache.Shutdown()
		c.clusters.Close()
	})
}

// record writes an audit entry for verb on ref. A failed write is logged and
// never fails the user's action.
func (c *Core) record(verb string, ref stream.ObjectRef, err error) {
	if c.audit == nil {
		return
	}
	e := audit.Entry{
		TS: time.Now().UTC(), User: c.user, Cluster: ref.Cluster, Verb: verb,
		Group: ref.GVR.Group, Version: ref.GVR.Version, Resource: ref.GVR.Resource,
		Namespace: ref.Namespace, Name: ref.Name, Result: "ok",
	}
	if err != nil {
		e.Result = "error"
		e.Error = apierr.As(err).Message
	}
	if aerr := c.audit.Record(e); aerr != nil {
		slog.Error("core: audit write failed", "verb", verb, "cluster", ref.Cluster, "name", ref.Name, "err", aerr)
	}
}

// wrap converts err to *apierr.Error, keeping a nil error untyped-nil.
func wrap(err error) error {
	if err == nil {
		return nil
	}
	return apierr.As(err)
}
