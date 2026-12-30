package stream

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	toolscache "k8s.io/client-go/tools/cache"
	"k8s.io/utils/clock"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cache"
	clusterpkg "github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/resources"
)

// Hub defaults.
const (
	DefaultBatch      = 150 * time.Millisecond
	DefaultQueueLimit = 2000
	// DefaultMaxSubscriptions caps concurrent table and object subscriptions.
	DefaultMaxSubscriptions = 256
)

// Event types emitted by the Hub.
const (
	EventSnapshot      = "snapshot"
	EventDelta         = "delta"
	EventResync        = "resync"
	EventObject        = "object"
	EventObjectDeleted = "object-deleted"
	// EventError terminates a subscription; Event.Error carries the cause.
	EventError = "error"
)

// ColumnSource resolves a resource type and its extra table columns on a cluster.
type ColumnSource func(cluster string, gvr resources.GVR) (rt resources.ResourceType, cols []resources.ColumnDef, err error)

// KubeSource returns the typed client of a connected cluster.
type KubeSource func(cluster string) (kubernetes.Interface, bool)

// HubOptions tunes a Hub. Zero values select defaults.
type HubOptions struct {
	Batch      time.Duration // delta window, default 150ms
	QueueLimit int           // pending keys per window before resync, default 2000
	Clock      clock.WithTicker

	MaxSubscriptions int // live subscriptions, default 256
}

// ObjectRef names one object for a detail subscription.
type ObjectRef struct {
	Cluster   string        `json:"cluster"`
	GVR       resources.GVR `json:"gvr"`
	Namespace string        `json:"namespace"`
	Name      string        `json:"name"`
}

// Hub turns shared informers into per-subscription UI event streams: a
// snapshot, then batched deltas, with a full resync when a batch overflows.
type Hub struct {
	cache *cache.Manager
	cols  ColumnSource
	kube  KubeSource
	emit  event.Emitter
	batch time.Duration
	limit int
	clock clock.WithTicker
	max   int

	seq atomic.Uint64

	mu      sync.Mutex
	subs    map[string]*subscription
	opening int // subscriptions being set up; they count towards max
	closed  bool
}

// NewHub builds a Hub over the informer cache c.
func NewHub(c *cache.Manager, cols ColumnSource, kube KubeSource, emit event.Emitter, opts HubOptions) *Hub {
	if opts.Batch <= 0 {
		opts.Batch = DefaultBatch
	}
	if opts.QueueLimit <= 0 {
		opts.QueueLimit = DefaultQueueLimit
	}
	if opts.Clock == nil {
		opts.Clock = clock.RealClock{}
	}
	if opts.MaxSubscriptions <= 0 {
		opts.MaxSubscriptions = DefaultMaxSubscriptions
	}
	return &Hub{
		max:   opts.MaxSubscriptions,
		cache: c,
		cols:  cols,
		kube:  kube,
		emit:  emit,
		batch: opts.Batch,
		limit: opts.QueueLimit,
		clock: opts.Clock,
		subs:  map[string]*subscription{},
	}
}

// source is one acquired informer feeding a subscription.
type source struct {
	cluster string
	h       *cache.Handle
	remove  func()
}

// subscription is the state of one Subscribe or SubscribeObject call. All
// fields below mu are guarded by it; events are emitted while holding it so
// that a subscription's events keep their order (emit is non-blocking).
type subscription struct {
	id      string
	emit    event.Emitter
	sources []source

	// list subscriptions
	match   func(Row) bool
	cols    map[string][]resources.ColumnDef
	headers []resources.ColumnHeader

	// object subscriptions
	ref *ObjectRef

	quit chan struct{} // nil for object subscriptions
	done chan struct{}

	// Progress counters, read by tests to synchronise without sleeping:
	// handled counts informer callbacks that have returned (including those
	// ignored), flushes counts batch ticks the loop has fully processed.
	handled atomic.Uint64
	flushes atomic.Uint64

	mu      sync.Mutex
	ready   bool                // initial snapshot/object emitted
	stopped bool                // unsubscribed
	co      *Coalescer          // list subscriptions
	known   map[string]struct{} // keys the UI holds, including pending changes
}

func (h *Hub) newID() string { return fmt.Sprintf("sub-%d", h.seq.Add(1)) }

// Subscribe starts a table subscription. It emits a snapshot before
// returning and then deltas every batch window.
func (h *Hub) Subscribe(ctx context.Context, q Query) (string, error) {
	match, err := Matcher(q)
	if err != nil {
		return "", err
	}
	if len(q.Clusters) == 0 {
		return "", apierr.New(apierr.Invalid, "no cluster selected")
	}
	if err := h.reserve(); err != nil {
		return "", err
	}
	registered := false
	defer func() {
		if !registered {
			h.unreserve()
		}
	}()
	s := &subscription{
		id:    h.newID(),
		emit:  h.emit,
		match: match,
		cols:  map[string][]resources.ColumnDef{},
		co:    NewCoalescer(h.limit),
		known: map[string]struct{}{},
	}

	// Resolve types and scopes for every cluster before acquiring anything.
	scopes := map[string][]string{}
	ssar := map[string]time.Duration{}
	for i, c := range q.Clusters {
		rt, cols, err := h.cols(c, q.GVR)
		if err != nil {
			return "", apierr.FromK8s(err)
		}
		sc, d, err := h.scopes(ctx, c, q.GVR, rt.Namespaced, q.Namespaces)
		if err != nil {
			return "", err
		}
		ssar[c] = d
		scopes[c] = sc
		s.cols[c] = cols
		if i == 0 {
			s.headers = headersFor(rt, cols)
		}
	}
	for _, c := range q.Clusters {
		for _, ns := range scopes[c] {
			hd, err := h.cache.Acquire(cache.WithSSAR(ctx, ssar[c]), cache.Key{Cluster: c, GVR: q.GVR, Namespace: ns})
			if err != nil {
				s.release()
				return "", err
			}
			s.sources = append(s.sources, source{cluster: c, h: hd})
		}
	}

	for i := range s.sources {
		s.sources[i].remove = s.sources[i].h.AddHandler(s.listHandler(s.sources[i].cluster))
	}
	s.mu.Lock()
	rows := s.snapshotLocked()
	s.emit(event.Event{Type: EventSnapshot, SubID: s.id, Columns: s.headers, Rows: rows})
	s.ready = true
	s.mu.Unlock()

	s.quit = make(chan struct{})
	s.done = make(chan struct{})
	go s.loop(h.clock.NewTicker(h.batch))
	registered = true // register consumes the reservation
	if err := h.register(s); err != nil {
		return "", err
	}
	return s.id, nil
}

// SubscribeObject starts a detail subscription on one object. It emits the
// current object before returning, then on every change, and object-deleted
// when it is removed. A missing object is not_found; no list/watch access to
// its resource is forbidden.
func (h *Hub) SubscribeObject(ctx context.Context, ref ObjectRef) (string, error) {
	if err := h.reserve(); err != nil {
		return "", err
	}
	registered := false
	defer func() {
		if !registered {
			h.unreserve()
		}
	}()

	rt, _, err := h.cols(ref.Cluster, ref.GVR)
	if err != nil {
		return "", apierr.FromK8s(err)
	}
	var namespaces []string
	if ref.Namespace != "" {
		namespaces = []string{ref.Namespace}
	}
	// Checked before Acquire: an informer refused by RBAC never syncs.
	sc, ssar, err := h.scopes(ctx, ref.Cluster, ref.GVR, rt.Namespaced, namespaces)
	if err != nil {
		return "", err
	}
	// One namespace gives one scope: cluster-wide ("") when allowed, so the
	// informer a table already runs is shared.
	hd, err := h.cache.Acquire(cache.WithSSAR(ctx, ssar), cache.Key{Cluster: ref.Cluster, GVR: ref.GVR, Namespace: sc[0]})
	if err != nil {
		return "", err
	}
	s := &subscription{id: h.newID(), emit: h.emit, ref: &ref}
	s.sources = []source{{cluster: ref.Cluster, h: hd}}
	s.sources[0].remove = hd.AddHandler(s.objectHandler())

	s.mu.Lock()
	key := ref.Name
	if ref.Namespace != "" {
		key = ref.Namespace + "/" + ref.Name
	}
	obj, exists, err := hd.Store().GetByKey(key)
	var m map[string]any
	if err == nil && exists {
		m = s.objectView(obj)
	}
	if m == nil {
		s.mu.Unlock()
		s.release()
		if err != nil {
			return "", apierr.FromK8s(err)
		}
		return "", apierr.New(apierr.NotFound, "%s %q not found", ref.GVR.Resource, key)
	}
	s.emit(event.Event{Type: EventObject, SubID: s.id, Object: m})
	s.ready = true
	s.mu.Unlock()
	registered = true // register consumes the reservation
	if err := h.register(s); err != nil {
		return "", err
	}
	return s.id, nil
}

// scopes runs the access check for gvr on cluster (see cache.Scopes) and
// reports how long it took.
func (h *Hub) scopes(ctx context.Context, cluster string, gvr resources.GVR, namespaced bool, namespaces []string) ([]string, time.Duration, error) {
	kube, ok := h.kube(cluster)
	if !ok || kube == nil {
		return nil, 0, apierr.New(apierr.Unreachable, "cluster %q is not connected", cluster)
	}
	start := time.Now()
	sc, err := cache.Scopes(ctx, kube, gvr, namespaced, namespaces)
	if err != nil {
		return nil, 0, apierr.FromK8s(err)
	}
	return sc, time.Since(start), nil
}

// reserve claims a subscription slot; register or unreserve gives it up.
func (h *Hub) reserve() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs)+h.opening >= h.max {
		return apierr.New(apierr.Invalid, "too many subscriptions")
	}
	h.opening++
	return nil
}

func (h *Hub) unreserve() {
	h.mu.Lock()
	h.opening--
	h.mu.Unlock()
}

// register turns s's reservation into a hub entry, or stops s if the hub has
// been closed.
func (h *Hub) register(s *subscription) error {
	h.mu.Lock()
	h.opening--
	if h.closed {
		h.mu.Unlock()
		s.stop()
		return apierr.New(apierr.Internal, "subscription hub closed")
	}
	h.subs[s.id] = s
	h.mu.Unlock()
	return nil
}

// Unsubscribe stops a subscription and releases its informers.
func (h *Hub) Unsubscribe(id string) error {
	h.mu.Lock()
	s, ok := h.subs[id]
	delete(h.subs, id)
	h.mu.Unlock()
	if !ok {
		return apierr.New(apierr.NotFound, "subscription %q not found", id)
	}
	s.stop()
	return nil
}

// Count is the number of live subscriptions.
func (h *Hub) Count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// DropCluster terminates every subscription that reads from cluster through
// conn (subscriptions on a newer connection are kept): each
// gets a terminal "error" event carrying err, is removed from the hub and
// releases its handles. A later Unsubscribe of such an id is not_found. A
// subscription spanning several clusters is terminated as a whole. Safe to
// call with no subscriptions and more than once.
func (h *Hub) DropCluster(cluster string, conn *clusterpkg.Conn, err *apierr.Error) {
	var dropped []*subscription
	h.mu.Lock()
	for id, s := range h.subs {
		if s.reads(cluster, conn) {
			dropped = append(dropped, s)
			delete(h.subs, id)
		}
	}
	h.mu.Unlock()
	for _, s := range dropped {
		s.mu.Lock()
		if !s.stopped {
			s.emit(event.Event{Type: EventError, SubID: s.id, Error: err})
		}
		s.mu.Unlock()
		s.stop()
	}
}

func (s *subscription) reads(cluster string, conn *clusterpkg.Conn) bool {
	for _, src := range s.sources {
		if src.cluster == cluster && src.h.Conn() == conn {
			return true
		}
	}
	return false
}

// Close stops every subscription; later subscribe calls fail. Idempotent.
func (h *Hub) Close() {
	h.mu.Lock()
	h.closed = true
	subs := h.subs
	h.subs = map[string]*subscription{}
	h.mu.Unlock()
	for _, s := range subs {
		s.stop()
	}
}

// stop ends s: no further events, ticker goroutine exited, handlers removed
// and then handles released (Release does not remove handlers).
func (s *subscription) stop() {
	s.mu.Lock()
	s.stopped = true
	s.mu.Unlock()
	if s.quit != nil {
		close(s.quit)
		<-s.done
	}
	s.release()
}

func (s *subscription) release() {
	for _, src := range s.sources {
		if src.remove != nil {
			src.remove()
		}
	}
	for _, src := range s.sources {
		src.h.Release()
	}
}

func (s *subscription) loop(t clock.Ticker) {
	defer close(s.done)
	defer t.Stop()
	for {
		select {
		case <-s.quit:
			return
		case <-t.C():
			s.flush()
			s.flushes.Add(1)
		}
	}
}

// flush emits the pending batch, or a resync after an overflow.
func (s *subscription) flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	added, updated, removed, overflow := s.co.Flush()
	if overflow {
		// Built after Flush so it reflects the latest store state; later
		// changes go into the now-empty coalescer.
		rows := s.snapshotLocked()
		s.emit(event.Event{Type: EventResync, SubID: s.id, Columns: s.headers, Rows: rows})
		return
	}
	if len(added)+len(updated)+len(removed) == 0 {
		return
	}
	s.emit(event.Event{Type: EventDelta, SubID: s.id, Added: added, Updated: updated, Removed: removed})
}

// snapshotLocked builds the sorted, filtered rows of every source and resets
// the known-key set to them. Caller holds s.mu.
func (s *subscription) snapshotLocked() []Row {
	rows := []Row{}
	s.known = map[string]struct{}{}
	for _, src := range s.sources {
		for _, obj := range src.h.Store().List() {
			r, ok := s.row(src.cluster, obj)
			if !ok || !s.match(r) {
				continue
			}
			if _, dup := s.known[r.Key]; dup {
				continue
			}
			s.known[r.Key] = struct{}{}
			rows = append(rows, r)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Key < b.Key
	})
	return rows
}

// row builds a Row, reporting false when the object could not be converted.
func (s *subscription) row(cluster string, obj any) (Row, bool) {
	ro, ok := obj.(runtime.Object)
	if !ok {
		return Row{}, false
	}
	r := BuildRow(cluster, ro, s.cols[cluster])
	if r.Key == "" || strings.HasSuffix(r.Key, "/") {
		return Row{}, false
	}
	return r, true
}

// listHandler feeds informer events of one cluster into the coalescer.
// Events before the snapshot are dropped (the store already reflects them),
// as are initial-list replays (the snapshot is at least as new).
func (s *subscription) listHandler(cluster string) toolscache.ResourceEventHandler {
	return toolscache.ResourceEventHandlerDetailedFuncs{
		AddFunc: func(obj any, isInInitialList bool) {
			defer s.handled.Add(1)
			if isInInitialList {
				return
			}
			r, ok := s.row(cluster, obj)
			if !ok {
				return
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.live() && s.match(r) {
				s.upsertLocked(r)
			}
		},
		UpdateFunc: func(oldObj, newObj any) {
			defer s.handled.Add(1)
			r, ok := s.row(cluster, newObj)
			if !ok {
				return
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if !s.live() {
				return
			}
			if s.match(r) {
				s.upsertLocked(r)
			} else {
				s.removeLocked(r.Key)
			}
		},
		DeleteFunc: func(obj any) {
			defer s.handled.Add(1)
			if d, ok := obj.(toolscache.DeletedFinalStateUnknown); ok {
				obj = d.Obj
			}
			r, ok := s.row(cluster, obj)
			if !ok {
				return
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.live() {
				s.removeLocked(r.Key)
			}
		},
	}
}

func (s *subscription) live() bool { return s.ready && !s.stopped }

// upsertLocked records r as added or updated depending on whether the UI
// already holds its key.
func (s *subscription) upsertLocked(r Row) {
	if _, ok := s.known[r.Key]; ok {
		s.co.Update(r)
		return
	}
	s.known[r.Key] = struct{}{}
	s.co.Add(r)
}

// removeLocked records the removal of key if the UI holds it.
func (s *subscription) removeLocked(key string) {
	if _, ok := s.known[key]; !ok {
		return
	}
	delete(s.known, key)
	s.co.Remove(key)
}

// objectHandler emits object / object-deleted for the referenced object.
func (s *subscription) objectHandler() toolscache.ResourceEventHandler {
	changed := func(obj any) {
		if !s.isRef(obj) {
			return
		}
		m := s.objectView(obj)
		if m == nil {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.live() {
			s.emit(event.Event{Type: EventObject, SubID: s.id, Object: m})
		}
	}
	return toolscache.ResourceEventHandlerDetailedFuncs{
		AddFunc: func(obj any, isInInitialList bool) {
			defer s.handled.Add(1)
			if !isInInitialList {
				changed(obj)
			}
		},
		UpdateFunc: func(_, newObj any) {
			defer s.handled.Add(1)
			changed(newObj)
		},
		DeleteFunc: func(obj any) {
			defer s.handled.Add(1)
			if d, ok := obj.(toolscache.DeletedFinalStateUnknown); ok {
				obj = d.Obj
			}
			if !s.isRef(obj) {
				return
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.live() {
				s.emit(event.Event{Type: EventObjectDeleted, SubID: s.id})
			}
		},
	}
}

func (s *subscription) isRef(obj any) bool {
	o, ok := obj.(metav1.Object)
	return ok && o.GetName() == s.ref.Name && o.GetNamespace() == s.ref.Namespace
}

// objectView is the copy of obj an object subscription sends.
func (s *subscription) objectView(obj any) map[string]any {
	m := objectMap(obj)
	if m != nil {
		resources.MaskExposedSecrets(s.ref.GVR, m)
	}
	return m
}

// objectMap returns a copy of obj's content as a plain map, or nil.
func objectMap(obj any) map[string]any {
	switch o := obj.(type) {
	case *unstructured.Unstructured:
		return o.DeepCopy().UnstructuredContent()
	case *metav1.PartialObjectMetadata:
		m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(o)
		if err != nil {
			return nil
		}
		return m
	}
	return nil
}

// headersFor is Name, Namespace (namespaced types only), then the type's
// columns. Age is derived client-side from Row.CreatedAt.
func headersFor(rt resources.ResourceType, cols []resources.ColumnDef) []resources.ColumnHeader {
	hs := []resources.ColumnHeader{{Name: "Name", Type: "string"}}
	if rt.Namespaced {
		hs = append(hs, resources.ColumnHeader{Name: "Namespace", Type: "string"})
	}
	for _, c := range cols {
		hs = append(hs, c.Header)
	}
	return hs
}
