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
// Core.typesMu and Core.cfgMu are leaves: nothing is called on the cache,
// hub or cluster manager while either is held, except cluster.Manager.List
// (which takes only cluster.Manager.mu) under cfgMu.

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

	cfgMu sync.Mutex
	cfg   *config.Config

	typesMu sync.Mutex
	types   map[string]*clusterTypes

	shutdownOnce sync.Once
}

var _ API = (*Core)(nil)

// New wires a Core over deps.
func New(deps Deps) *Core {
	emit := deps.Emit
	if emit == nil {
		emit = func(event.Event) {}
	}
	cfg := deps.Config
	if cfg == nil {
		cfg = &config.Config{}
	}
	c := &Core{
		dir:      deps.ConfigDir,
		clusters: deps.Clusters,
		cache:    deps.Cache,
		sessions: deps.Sessions,
		audit:    deps.Audit,
		emit:     emit,
		user:     audit.CurrentUser(),
		cfg:      cfg,
		types:    map[string]*clusterTypes{},
		logsFn:   ops.StreamLogs,
		execFn:   ops.Exec,
	}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	if c.sessions == nil {
		c.sessions = ops.NewRegistry(emit)
	}
	c.hub = deps.Hub
	if c.hub == nil {
		c.hub = stream.NewHub(c.cache, c.columnSource, c.kubeSource, emit, stream.HubOptions{})
	}
	return c
}

// kubeSource is the hub's non-blocking typed-client lookup.
func (c *Core) kubeSource(id string) (kubernetes.Interface, bool) {
	conn, ok := c.clusters.Get(id)
	if !ok || conn == nil {
		return nil, false
	}
	return conn.Kube, true
}

// conn returns the live connection for id, connecting if necessary.
func (c *Core) conn(ctx context.Context, id string) (*cluster.Conn, error) {
	if conn, ok := c.clusters.Get(id); ok && conn != nil {
		return conn, nil
	}
	conn, err := c.clusters.Connect(ctx, id)
	if err != nil {
		return nil, apierr.As(err)
	}
	return conn, nil
}

func (c *Core) tags(id string) config.ClusterTags {
	c.cfgMu.Lock()
	defer c.cfgMu.Unlock()
	return c.cfg.Tags(id)
}

// ListClusters returns every known cluster.
func (c *Core) ListClusters(_ context.Context) ([]cluster.Info, error) {
	c.cfgMu.Lock()
	defer c.cfgMu.Unlock()
	return c.clusters.List(), nil
}

// ConnectCluster connects to id.
func (c *Core) ConnectCluster(ctx context.Context, id string) error {
	_, err := c.clusters.Connect(ctx, id)
	return wrap(err)
}

// SetClusterTags records and persists the guard tags of a cluster, then
// emits its updated cluster-state.
func (c *Core) SetClusterTags(_ context.Context, id string, tags config.ClusterTags) error {
	c.cfgMu.Lock()
	var info *cluster.Info
	for _, i := range c.clusters.List() {
		if i.ID == id {
			info = &i
			break
		}
	}
	if info == nil {
		c.cfgMu.Unlock()
		return apierr.New(apierr.NotFound, "cluster %q not found", id)
	}
	prev, had := c.cfg.Clusters[id]
	c.cfg.SetTags(id, tags)
	if err := c.cfg.Save(c.dir); err != nil {
		if had {
			c.cfg.Clusters[id] = prev
		} else {
			delete(c.cfg.Clusters, id)
		}
		c.cfgMu.Unlock()
		return apierr.As(err)
	}
	c.cfgMu.Unlock()
	info.Tags = tags
	c.emit(event.Event{Type: "cluster-state", Cluster: info})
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
	}, nil
}

// Shutdown closes every session (waiting at most timeout), then the hub, the
// informer cache and the cluster manager, in that order. Idempotent.
func (c *Core) Shutdown(timeout time.Duration) {
	c.shutdownOnce.Do(func() {
		done := make(chan struct{})
		go func() {
			c.sessions.CloseAll()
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
