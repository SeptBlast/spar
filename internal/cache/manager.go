// Package cache shares dynamic informers across UI subscriptions. Informers
// are reference counted per Key and stopped after an idle grace period.
package cache

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	toolscache "k8s.io/client-go/tools/cache"
	"k8s.io/utils/clock"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/resources"
)

// DefaultGrace is how long an unreferenced informer is kept running.
const DefaultGrace = 60 * time.Second

// Key identifies one informer. Namespace "" means cluster-wide.
type Key struct {
	Cluster   string
	GVR       resources.GVR
	Namespace string
}

// Options tunes a Manager. Zero values select defaults.
type Options struct {
	Grace time.Duration
	Clock clock.WithTicker
	// WatchList lets informers use WatchList (sendInitialEvents) streaming
	// for their initial sync when the WatchListClient feature gate is on.
	// It is off by default: kube-apiserver never compresses watch
	// responses, so a WatchList initial sync moves ~8x the bytes of a
	// gzip-compressed LIST (5.7k pods: 48 MB vs 6 MB), which dominates cold
	// sync on bandwidth-limited links. See Task 27.
	WatchList bool
	// OnAuthError is called when an informer's LIST or WATCH fails with a
	// 401 or an exec credential plugin error (cluster.IsAuthError). conn is the
	// connection the failing informer was built on; the callback must act on
	// it only if it is still current (cluster.Manager.MarkAuthExpired does).
	// The manager has by then stopped every informer built on conn. It runs on
	// the informer's goroutine with no cache lock held, and may be called
	// once per informer that failed before it was stopped.
	//
	// 403 Forbidden is not reported here: it is RBAC on one resource, not
	// expired credentials. It is only recorded for that informer's GVR (it
	// fails that Acquire) and the cluster and its other informers keep
	// running.
	OnAuthError func(cluster string, conn *cluster.Conn, err error)
	// OnForbidden is called when an informer's LIST or WATCH is refused
	// with 403 (RBAC denies the resource). The cluster stays connected; the
	// callback marks it degraded (spec §4.7). Same calling rules as
	// OnAuthError; it may run once per retry.
	OnForbidden func(cluster string, conn *cluster.Conn, gvr resources.GVR, err error)
	// OnUnreachable is called when an informer's LISTs and WATCHes keep
	// failing without any answer from the API server. Same calling rules as
	// OnAuthError, but the informers are left running; it repeats while the
	// failures last.
	OnUnreachable func(cluster string, conn *cluster.Conn, err error)
}

// Manager owns the shared informers.
type Manager struct {
	conns     func(id string) (*cluster.Conn, bool)
	grace     time.Duration
	clock     clock.WithTicker
	watchList bool
	onAuth    func(cluster string, conn *cluster.Conn, err error)
	onDenied  func(cluster string, conn *cluster.Conn, gvr resources.GVR, err error)
	onDown    func(cluster string, conn *cluster.Conn, err error)

	mu      sync.Mutex
	entries map[Key]*entry
	closed  bool

	timings timingLog
}

type entry struct {
	inf    toolscache.SharedIndexInformer
	probe  *syncProbe
	synced atomic.Bool
	timed  sync.Once
	stop   chan struct{}
	conn   *cluster.Conn // the connection the informer was built on
	refs   int
	// minGrace is the shortest idle grace a caller asked for (WithMinGrace).
	minGrace time.Duration
	// denied is closed at the first LIST refused with 403, after deniedErr
	// is set: waiting for a sync that RBAC forbids would only time out.
	denied    chan struct{}
	deniedErr error
	denyOnce  sync.Once
	// graceCancel is non-nil while the entry is in its idle grace period.
	graceCancel chan struct{}

	errMu   sync.Mutex
	lastErr error
}

func (e *entry) deny(err error) {
	e.denyOnce.Do(func() {
		e.deniedErr = err
		close(e.denied)
	})
}

func (e *entry) setErr(err error) {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return
	}
	e.errMu.Lock()
	e.lastErr = err
	e.errMu.Unlock()
}

func (e *entry) err() error {
	e.errMu.Lock()
	defer e.errMu.Unlock()
	return e.lastErr
}

// NewManager builds a Manager resolving cluster IDs through conns.
func NewManager(conns func(id string) (*cluster.Conn, bool), opts Options) *Manager {
	if opts.Grace <= 0 {
		opts.Grace = DefaultGrace
	}
	if opts.Clock == nil {
		opts.Clock = clock.RealClock{}
	}
	return &Manager{
		conns:     conns,
		grace:     opts.Grace,
		clock:     opts.Clock,
		watchList: opts.WatchList,
		onAuth:    opts.OnAuthError,
		onDenied:  opts.OnForbidden,
		onDown:    opts.OnUnreachable,
		entries:   map[Key]*entry{},
	}
}

// SyncTimeoutError is Acquire giving up on a cache that reported no failure:
// it is still loading, and goes on doing so for the grace period.
type SyncTimeoutError struct{ err *apierr.Error }

func (e *SyncTimeoutError) Error() string { return e.err.Error() }

// Unwrap gives the *apierr.Error the UI gets.
func (e *SyncTimeoutError) Unwrap() error { return e.err }

type minGraceKey struct{}

// WithMinGrace asks that the informer an Acquire with ctx returns stay at
// least d after its last release: for a caller that polls every less than d
// and would else list again each time.
func WithMinGrace(ctx context.Context, d time.Duration) context.Context {
	return context.WithValue(ctx, minGraceKey{}, d)
}

func minGraceFrom(ctx context.Context) time.Duration {
	d, _ := ctx.Value(minGraceKey{}).(time.Duration)
	return d
}

// Acquire returns a Handle on the informer for k, starting it on first use,
// and waits (bounded by ctx) until its cache has synced. A LIST refused by
// RBAC fails it at once with Forbidden. An informer built on a connection
// that is no longer the cluster's current one is stopped and rebuilt.
func (m *Manager) Acquire(ctx context.Context, k Key) (*Handle, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, apierr.New(apierr.Internal, "cache shut down")
	}
	conn, found := m.conns(k.Cluster)
	e, ok := m.entries[k]
	// An unreachable cluster's informers stay, to resume with its connection.
	if ok && (found && e.conn != conn || !found && !e.conn.Retained()) {
		m.stopLocked(k, e)
		ok = false
	}
	if !found || conn == nil {
		m.mu.Unlock()
		return nil, apierr.New(apierr.Unreachable, "cluster %q is not connected", k.Cluster)
	}
	if !ok {
		e = newEntry(conn, k, ssarFrom(ctx), m.watchList, m.clock, reports{
			auth: func(err error) { m.authFailed(k.Cluster, conn, err) },
			denied: func(err error) {
				if m.onDenied != nil {
					m.onDenied(k.Cluster, conn, k.GVR, err)
				}
			},
			down: func(err error) {
				if m.onDown != nil {
					m.onDown(k.Cluster, conn, err)
				}
			},
		})
		m.entries[k] = e
		e.run(k, &m.timings)
	}
	e.refs++
	e.minGrace = max(e.minGrace, minGraceFrom(ctx))
	if e.graceCancel != nil {
		close(e.graceCancel)
		e.graceCancel = nil
	}
	m.mu.Unlock()

	h := &Handle{m: m, k: k, e: e}
	if waitSynced(ctx, e) {
		e.recordSync(k, &m.timings)
		return h, nil
	}
	h.Release()
	select {
	case <-e.denied:
		return nil, apierr.FromK8s(e.deniedErr)
	default:
	}
	if err := e.err(); err != nil {
		return nil, apierr.FromK8s(err)
	}
	select {
	case <-e.stop:
		return nil, apierr.New(apierr.Internal, "cache shut down")
	default:
	}
	return nil, &SyncTimeoutError{apierr.New(apierr.Unreachable, "timed out waiting for %s cache to sync", k.GVR.Resource)}
}

// Peek returns a copy of the object named key ("ns/name", or "name" for a
// cluster-scoped kind) from an informer that is already running and synced
// for k, or for k's whole cluster (Namespace ""). It never starts an
// informer and never contacts the cluster; ok is false when no synced
// informer of the cluster's current connection holds the object.
func (m *Manager) Peek(k Key, key string) (obj any, ok bool) {
	keys := []Key{k}
	if k.Namespace != "" {
		keys = append(keys, Key{Cluster: k.Cluster, GVR: k.GVR})
	}
	m.mu.Lock()
	conn, _ := m.conns(k.Cluster)
	var found []*entry
	for _, kk := range keys {
		if e, has := m.entries[kk]; has && e.conn == conn {
			found = append(found, e)
		}
	}
	m.mu.Unlock()
	for _, e := range found {
		if !e.inf.HasSynced() {
			continue
		}
		o, exists, err := e.inf.GetStore().GetByKey(key)
		if err != nil || !exists {
			continue
		}
		if ro, isObj := o.(runtime.Object); isObj {
			return ro.DeepCopyObject(), true
		}
		return o, true
	}
	return nil, false
}

// PeekList returns the objects of the informer for exactly k when it is
// already running on the cluster's current connection and has synced. It never
// starts an informer, takes no reference and never contacts the cluster. The
// objects are the cache's own, not copies: callers must not modify them.
func (m *Manager) PeekList(k Key) (items []any, ok bool) {
	m.mu.Lock()
	conn, found := m.conns(k.Cluster)
	e := m.entries[k]
	m.mu.Unlock()
	if !found || e == nil || e.conn != conn || !e.inf.HasSynced() {
		return nil, false
	}
	return e.inf.GetStore().List(), true
}

// waitSynced blocks until e has synced, ctx ends, e is stopped or its LIST is
// forbidden.
func waitSynced(ctx context.Context, e *entry) bool {
	if e.inf.HasSynced() {
		return true
	}
	done := make(chan struct{})
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
		case <-e.stop:
		case <-e.denied:
		case <-finished:
		}
	}()
	// HasSynced again: the sync may have won against a later wake-up.
	return toolscache.WaitForCacheSync(done, e.inf.HasSynced) || e.inf.HasSynced()
}

// reports are the failure callbacks of one informer.
type reports struct {
	auth, denied, down func(error)
}

func newEntry(conn *cluster.Conn, k Key, ssar time.Duration, watchList bool, clk clock.PassiveClock, on reports) *entry {
	gvr := k.GVR.ToSchema()
	indexers := toolscache.Indexers{toolscache.NamespaceIndex: toolscache.MetaNamespaceIndexFunc}
	probe := newSyncProbe(ssar)
	e := &entry{stop: make(chan struct{}), denied: make(chan struct{}), probe: probe, conn: conn}
	checkDenied := func(o runtime.Object, err error) (runtime.Object, error) {
		if k8serrors.IsForbidden(err) {
			e.deny(err)
		}
		return o, err
	}
	// Network failures are seen here, not in the watch error handler: the
	// reflector retries a refused WATCH without ever calling it.
	streak := NewOutage(clk)
	observe := func(ctx context.Context, err error) {
		if ctx.Err() == nil && streak.Observe(err, conn.ExecAuth) {
			on.down(err)
		}
	}
	var (
		lw      *toolscache.ListWatch
		client  any
		example runtime.Object
	)
	if k.GVR.Group == "" && k.GVR.Resource == "secrets" {
		// Secret payloads never enter the cache: metadata only.
		ri := conn.Metadata.Resource(gvr).Namespace(k.Namespace)
		lw = probe.listWatch(
			func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
				l, err := ri.List(ctx, o)
				observe(ctx, err)
				return checkDenied(l, err)
			},
			func(ctx context.Context, o metav1.ListOptions) (watch.Interface, error) {
				w, err := ri.Watch(ctx, o)
				observe(ctx, err)
				return w, err
			}, &e.synced)
		client, example = conn.Metadata, &metav1.PartialObjectMetadata{}
	} else {
		ri := conn.Dynamic.Resource(gvr).Namespace(k.Namespace)
		lw = probe.listWatch(
			func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
				l, err := ri.List(ctx, o)
				observe(ctx, err)
				return checkDenied(l, err)
			},
			func(ctx context.Context, o metav1.ListOptions) (watch.Interface, error) {
				w, err := ri.Watch(ctx, o)
				observe(ctx, err)
				return w, err
			}, &e.synced)
		client, example = conn.Dynamic, &unstructured.Unstructured{}
	}
	if !watchList {
		client = noWatchList{}
	}
	e.inf = toolscache.NewSharedIndexInformerWithOptions(
		toolscache.ToListWatcherWithWatchListSemantics(lw, client),
		example,
		toolscache.SharedIndexInformerOptions{Indexers: indexers, ObjectDescription: gvr.String()},
	)
	// Both setters only fail once the informer has started; it has not.
	_ = e.inf.SetTransform(StripTransform)
	_ = e.inf.SetWatchErrorHandlerWithContext(func(ctx context.Context, r *toolscache.Reflector, err error) {
		e.setErr(err)
		if cluster.IsAuthError(err, conn.ExecAuth) {
			// Stop re-listing: with an exec user client-go would re-run
			// the credential plugin on the next 401. (client-go has already
			// refreshed once for this 401; that single run is unavoidable.)
			on.auth(err)
			return
		}
		if k8serrors.IsForbidden(err) {
			on.denied(err)
		}
		toolscache.DefaultWatchErrorHandler(ctx, r, err)
	})
	return e
}

// noWatchList makes a reflector skip WatchList and sync with LIST, which
// kube-apiserver gzip-compresses (watch responses never are).
type noWatchList struct{}

func (noWatchList) IsWatchListSemanticsUnSupported() bool { return true }

// run starts e's informer and records its SyncTiming in log once synced.
func (e *entry) run(k Key, log *timingLog) {
	go e.inf.Run(e.stop)
	go func() {
		if toolscache.WaitForCacheSync(e.stop, e.inf.HasSynced) {
			e.recordSync(k, log)
		}
	}()
}

// recordSync logs e's SyncTiming once, after its store has synced. Acquire
// calls it too, so the timing is visible as soon as Acquire returns.
func (e *entry) recordSync(k Key, log *timingLog) {
	e.timed.Do(func() {
		e.synced.Store(true)
		log.add(e.probe.result(k, len(e.inf.GetStore().ListKeys())))
	})
}

// SetGrace changes the idle grace period for informers released from now
// on; informers already waiting keep their timer. d <= 0 means DefaultGrace.
func (m *Manager) SetGrace(d time.Duration) {
	if d <= 0 {
		d = DefaultGrace
	}
	m.mu.Lock()
	m.grace = d
	m.mu.Unlock()
}

// release drops one reference to e, starting the grace timer at zero.
func (m *Manager) release(k Key, e *entry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries[k] != e {
		return // already stopped (shutdown)
	}
	e.refs--
	if e.refs > 0 {
		return
	}
	cancel := make(chan struct{})
	e.graceCancel = cancel
	timer := m.clock.NewTimer(max(m.grace, e.minGrace))
	go func() {
		select {
		case <-timer.C():
			m.expire(k, e, cancel)
		case <-cancel:
			timer.Stop()
		}
	}()
}

func (m *Manager) expire(k Key, e *entry, cancel chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries[k] != e || e.refs != 0 || e.graceCancel != cancel {
		return
	}
	e.graceCancel = nil
	close(e.stop)
	delete(m.entries, k)
}

// authFailed handles a credential failure of an informer built on conn.
// Every informer built on that same connection is stopped at once, without
// waiting for the grace period, and then OnAuthError runs. Informers of a
// newer connection (the user reconnected) are untouched, and the callback
// receives conn so the cluster manager can make the same check atomically
// under its own lock. No cache lock is held while calling out.
func (m *Manager) authFailed(clusterID string, conn *cluster.Conn, err error) {
	m.StopCluster(clusterID, conn)
	if m.onAuth != nil {
		m.onAuth(clusterID, conn, err)
	}
}

// StopCluster stops every informer of the cluster that was built on conn,
// immediately, ignoring references and the grace period. Handles already held
// stay valid but frozen: their stores keep the last data, Release is a no-op,
// and new Acquire calls build fresh informers. Idempotent (it runs both from
// authFailed and from Core's disconnect hook).
func (m *Manager) StopCluster(clusterID string, conn *cluster.Conn) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, e := range m.entries {
		if k.Cluster == clusterID && e.conn == conn {
			m.stopLocked(k, e)
		}
	}
}

// stopLocked stops e and forgets it. Callers hold m.mu.
func (m *Manager) stopLocked(k Key, e *entry) {
	if e.graceCancel != nil {
		close(e.graceCancel)
		e.graceCancel = nil
	}
	close(e.stop)
	delete(m.entries, k)
}

// ActiveCount is the number of running informers, including those in grace.
func (m *Manager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.entries)
}

// Shutdown stops every informer; later Acquire calls fail. Idempotent.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.closed = true
	for k, e := range m.entries {
		m.stopLocked(k, e)
	}
}

// Handle is one reference to a shared informer.
type Handle struct {
	m    *Manager
	k    Key
	e    *entry
	once sync.Once
}

// Conn is the connection the informer was built on.
func (h *Handle) Conn() *cluster.Conn { return h.e.conn }

// Store is the informer's (shared, read-only) object store.
func (h *Handle) Store() toolscache.Store { return h.e.inf.GetStore() }

// AddHandler registers h on the informer; the returned func removes it and
// is safe to call more than once.
func (h *Handle) AddHandler(handler toolscache.ResourceEventHandler) (remove func()) {
	reg, err := h.e.inf.AddEventHandler(handler)
	if err != nil {
		return func() {} // informer already stopped
	}
	var once sync.Once
	return func() {
		once.Do(func() { _ = h.e.inf.RemoveEventHandler(reg) })
	}
}

// Release drops this handle's reference. Calls after the first are no-ops.
func (h *Handle) Release() {
	h.once.Do(func() { h.m.release(h.k, h.e) })
}
