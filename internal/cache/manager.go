// Package cache shares dynamic informers across UI subscriptions. Informers
// are reference counted per Key and stopped after an idle grace period.
package cache

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/metadata/metadatainformer"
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
}

// Manager owns the shared informers.
type Manager struct {
	conns func(id string) (*cluster.Conn, bool)
	grace time.Duration
	clock clock.WithTicker

	mu      sync.Mutex
	entries map[Key]*entry
	closed  bool
}

type entry struct {
	inf  toolscache.SharedIndexInformer
	stop chan struct{}
	refs int
	// graceCancel is non-nil while the entry is in its idle grace period.
	graceCancel chan struct{}

	errMu   sync.Mutex
	lastErr error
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
		conns:   conns,
		grace:   opts.Grace,
		clock:   opts.Clock,
		entries: map[Key]*entry{},
	}
}

// Acquire returns a Handle on the informer for k, starting it on first use,
// and waits (bounded by ctx) until its cache has synced.
func (m *Manager) Acquire(ctx context.Context, k Key) (*Handle, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, apierr.New(apierr.Internal, "cache shut down")
	}
	e, ok := m.entries[k]
	if !ok {
		conn, found := m.conns(k.Cluster)
		if !found || conn == nil {
			m.mu.Unlock()
			return nil, apierr.New(apierr.Unreachable, "cluster %q is not connected", k.Cluster)
		}
		e = newEntry(conn, k)
		m.entries[k] = e
		go e.inf.Run(e.stop)
	}
	e.refs++
	if e.graceCancel != nil {
		close(e.graceCancel)
		e.graceCancel = nil
	}
	m.mu.Unlock()

	h := &Handle{m: m, k: k, e: e}
	if waitSynced(ctx, e) {
		return h, nil
	}
	h.Release()
	if err := e.err(); err != nil {
		return nil, apierr.FromK8s(err)
	}
	select {
	case <-e.stop:
		return nil, apierr.New(apierr.Internal, "cache shut down")
	default:
	}
	return nil, apierr.New(apierr.Unreachable, "timed out waiting for %s cache to sync", k.GVR.Resource)
}

// waitSynced blocks until e has synced, ctx ends or e is stopped.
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
		case <-finished:
		}
	}()
	return toolscache.WaitForCacheSync(done, e.inf.HasSynced)
}

func newEntry(conn *cluster.Conn, k Key) *entry {
	gvr := k.GVR.ToSchema()
	indexers := toolscache.Indexers{toolscache.NamespaceIndex: toolscache.MetaNamespaceIndexFunc}
	var inf toolscache.SharedIndexInformer
	if k.GVR.Group == "" && k.GVR.Resource == "secrets" {
		// Secret payloads never enter the cache: metadata only.
		inf = metadatainformer.NewFilteredMetadataInformer(conn.Metadata, gvr, k.Namespace, 0, indexers, nil).Informer()
	} else {
		inf = dynamicinformer.NewFilteredDynamicInformer(conn.Dynamic, gvr, k.Namespace, 0, indexers, nil).Informer()
	}
	e := &entry{inf: inf, stop: make(chan struct{})}
	// Both setters only fail once the informer has started; it has not.
	_ = inf.SetTransform(StripTransform)
	_ = inf.SetWatchErrorHandlerWithContext(func(ctx context.Context, r *toolscache.Reflector, err error) {
		e.setErr(err)
		toolscache.DefaultWatchErrorHandler(ctx, r, err)
	})
	return e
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
	timer := m.clock.NewTimer(m.grace)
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
		if e.graceCancel != nil {
			close(e.graceCancel)
			e.graceCancel = nil
		}
		close(e.stop)
		delete(m.entries, k)
	}
}

// Handle is one reference to a shared informer.
type Handle struct {
	m    *Manager
	k    Key
	e    *entry
	once sync.Once
}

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
