package core

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	toolscache "k8s.io/client-go/tools/cache"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cache"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/resources"
)

// crdGVR is the informer that invalidates the per-cluster type cache.
var crdGVR = resources.GVR{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}

const (
	// crdWatchTimeout bounds the CRD informer's initial sync.
	crdWatchTimeout = 10 * time.Second
	// unwatchedTTL is how long types stay cached when CRDs cannot be watched.
	unwatchedTTL = 30 * time.Second
	// partialTTL is how long a discovery result missing some API groups is
	// served to table lookups.
	partialTTL = time.Minute
	// columnLookupTimeout bounds a hub column lookup that misses the cache.
	columnLookupTimeout = 30 * time.Second
)

// typeSet is one discovery result for a cluster.
type typeSet struct {
	types   []resources.ResourceType
	byGVR   map[resources.GVR]resources.ResourceType
	crds    map[schema.GroupKind]*unstructured.Unstructured
	expires time.Time // zero: valid until invalidated
	partial bool      // some API groups failed discovery
}

// clusterTypes caches a cluster's resource types and compiled columns. The
// set and cols are dropped together whenever the CRD informer fires.
type clusterTypes struct {
	loadMu sync.Mutex // serialises loads; see the lock order in core.go

	// Guarded by Core.typesMu.
	set  *typeSet
	cols map[resources.GVR][]resources.ColumnDef
	gen  uint64
	// epoch counts drops of the cluster (releaseCRDWatchesFor). Unlike gen
	// it is not bumped by CRD events.
	epoch  uint64
	handle *cache.Handle
	remove func()
}

func (c *Core) clusterTypesFor(id string) *clusterTypes {
	c.typesMu.Lock()
	defer c.typesMu.Unlock()
	ct := c.types[id]
	if ct == nil {
		ct = &clusterTypes{}
		c.types[id] = ct
	}
	return ct
}

// cachedLocked returns ct's live set, or nil. Callers hold c.typesMu.
func (ct *clusterTypes) cachedLocked() *typeSet {
	if ct.set == nil || (!ct.set.expires.IsZero() && time.Now().After(ct.set.expires)) {
		return nil
	}
	return ct.set
}

// invalidate drops a cluster's cached types and columns.
func (c *Core) invalidate(id string) {
	c.typesMu.Lock()
	defer c.typesMu.Unlock()
	if ct := c.types[id]; ct != nil {
		ct.set, ct.cols = nil, nil
		ct.gen++
	}
}

// ListResourceTypes returns the cluster's resource types, cached until a CRD
// is added, updated or deleted. The UI calls it to load and to refresh, so a
// cached result with failed API groups is discovered again.
func (c *Core) ListResourceTypes(ctx context.Context, clusterID string) ([]resources.ResourceType, error) {
	ts, err := c.loadTypes(ctx, clusterID, false)
	if err != nil {
		return nil, err
	}
	return append([]resources.ResourceType(nil), ts.types...), nil
}

// typesFor returns the cached type set of id, discovering it on a miss.
func (c *Core) typesFor(ctx context.Context, id string) (*typeSet, error) {
	return c.loadTypes(ctx, id, true)
}

// loadTypes is typesFor; usePartial false treats a cached partial set as a
// miss.
func (c *Core) loadTypes(ctx context.Context, id string, usePartial bool) (*typeSet, error) {
	ct := c.clusterTypesFor(id)
	cached := func() *typeSet {
		c.typesMu.Lock()
		defer c.typesMu.Unlock()
		if ts := ct.cachedLocked(); ts != nil && (usePartial || !ts.partial) {
			return ts
		}
		return nil
	}
	if ts := cached(); ts != nil {
		return ts, nil
	}
	conn, err := c.conn(ctx, id)
	if err != nil {
		return nil, err
	}
	ts, err := c.discoverTypes(ctx, id, conn, ct, cached)
	if err != nil {
		// Outside loadMu: an expired credential drops the cluster.
		return nil, c.apiError(id, conn, err)
	}
	return ts, nil
}

// discoverTypes discovers and caches the types of id on conn, one caller at
// a time; cached is asked again once it is this caller's turn.
func (c *Core) discoverTypes(ctx context.Context, id string, conn *cluster.Conn, ct *clusterTypes, cached func() *typeSet) (*typeSet, error) {
	ct.loadMu.Lock()
	defer ct.loadMu.Unlock()
	if ts := cached(); ts != nil {
		return ts, nil
	}
	c.typesMu.Lock()
	watched := ct.handle != nil
	c.typesMu.Unlock()

	if !watched {
		watched = c.watchCRDs(ctx, id, ct)
	}
	// Read gen after the handler is registered so any CRD event from here on
	// prevents a stale set from being stored.
	c.typesMu.Lock()
	gen := ct.gen
	h := ct.handle
	c.typesMu.Unlock()

	var crds []*unstructured.Unstructured
	if h != nil {
		for _, o := range h.Store().List() {
			if u, ok := o.(*unstructured.Unstructured); ok {
				crds = append(crds, u)
			}
		}
	}
	disc := &groupFailures{DiscoveryInterface: c.discoveryFor(id, conn, crds, h != nil)}
	types, err := resources.Discover(disc, crds)
	if err != nil {
		return nil, apierr.As(err)
	}
	// Discover tolerates failed groups; a rejected credential is not one to
	// tolerate.
	for _, gerr := range disc.failed {
		if authFailure(gerr, conn.ExecAuth) {
			return nil, gerr
		}
	}
	ts := &typeSet{
		types: types,
		byGVR: make(map[resources.GVR]resources.ResourceType, len(types)),
		crds:  make(map[schema.GroupKind]*unstructured.Unstructured, len(crds)),
	}
	for _, rt := range types {
		ts.byGVR[rt.GVR] = rt
	}
	for _, u := range crds {
		g, _, _ := unstructured.NestedString(u.Object, "spec", "group")
		k, _, _ := unstructured.NestedString(u.Object, "spec", "names", "kind")
		ts.crds[schema.GroupKind{Group: g, Kind: k}] = u
	}
	switch ts.partial = len(disc.failed) > 0; {
	case !watched:
		ts.expires = time.Now().Add(unwatchedTTL)
	case ts.partial:
		ts.expires = time.Now().Add(partialTTL)
	}
	c.typesMu.Lock()
	if ct.gen == gen {
		ct.set, ct.cols = ts, map[resources.GVR][]resources.ColumnDef{}
	}
	c.typesMu.Unlock()
	return ts, nil
}

// groupFailures records the API groups a discovery could not read, which
// resources.Discover drops silently.
type groupFailures struct {
	discovery.DiscoveryInterface
	failed map[schema.GroupVersion]error
}

func (g *groupFailures) ServerPreferredResources() ([]*metav1.APIResourceList, error) {
	lists, err := g.DiscoveryInterface.ServerPreferredResources()
	var failed *discovery.ErrGroupDiscoveryFailed
	if errors.As(err, &failed) {
		g.failed = failed.Groups
	}
	return lists, err
}

// watchCRDs acquires the CRD informer of id and invalidates the type cache
// on every change. It reports false when CRDs cannot be watched.
func (c *Core) watchCRDs(ctx context.Context, id string, ct *clusterTypes) bool {
	actx, cancel := context.WithTimeout(ctx, crdWatchTimeout)
	defer cancel()
	c.typesMu.Lock()
	epoch := ct.epoch
	c.typesMu.Unlock()
	h, err := c.cache.Acquire(actx, cache.Key{Cluster: id, GVR: crdGVR})
	if err != nil {
		slog.Warn("core: cannot watch CRDs; resource types cached briefly", "cluster", id, "err", err)
		return false
	}
	remove := h.AddHandler(toolscache.ResourceEventHandlerDetailedFuncs{
		AddFunc: func(_ any, isInInitialList bool) {
			if !isInInitialList {
				c.invalidate(id)
			}
		},
		UpdateFunc: func(_, _ any) { c.invalidate(id) },
		DeleteFunc: func(any) { c.invalidate(id) },
	})
	if c.afterCRDAcquire != nil {
		c.afterCRDAcquire() // test seam
	}
	c.typesMu.Lock()
	if ct.epoch != epoch {
		// The cluster was dropped (credentials expired) while we were
		// acquiring: this handle belongs to the dead connection. Do not
		// keep it, or a reconnect would reuse a frozen informer.
		c.typesMu.Unlock()
		remove()
		h.Release()
		return false
	}
	ct.handle, ct.remove = h, remove
	c.typesMu.Unlock()
	return true
}

// releaseCRDWatches drops every CRD informer handle.
func (c *Core) releaseCRDWatches() { c.releaseCRDWatchesFor("", nil) }

// releaseCRDWatchesFor drops the CRD informer handle of cluster id (every
// cluster when id is empty) and, for one cluster, its cached types, so a
// later connect starts from fresh discovery and a fresh informer.
func (c *Core) releaseCRDWatchesFor(id string, conn *cluster.Conn) {
	type watch struct {
		h      *cache.Handle
		remove func()
	}
	c.typesMu.Lock()
	var ws []watch
	for cid, ct := range c.types {
		if id != "" && cid != id {
			continue
		}
		if id != "" && ct.handle != nil && ct.handle.Conn() != conn {
			continue // already re-watching on a newer connection
		}
		if ct.handle != nil {
			ws = append(ws, watch{ct.handle, ct.remove})
			ct.handle, ct.remove = nil, nil
		}
		if id != "" {
			ct.set, ct.cols = nil, nil
			ct.gen++
			ct.epoch++
		}
	}
	c.typesMu.Unlock()
	// Outside typesMu: Release takes cache.Manager's mutex.
	for _, w := range ws {
		w.remove()
		w.h.Release()
	}
}

// columnSource is the hub's ColumnSource. It serves compiled columns from the
// per-cluster cache, discovering only on a miss.
func (c *Core) columnSource(cluster string, gvr resources.GVR) (resources.ResourceType, []resources.ColumnDef, error) {
	ctx, cancel := context.WithTimeout(c.ctx, columnLookupTimeout)
	defer cancel()
	ts, err := c.typesFor(ctx, cluster)
	if err != nil {
		return resources.ResourceType{}, nil, err
	}
	return c.columnsFromSet(cluster, ts, gvr)
}

// columnsFromSet resolves gvr in ts and returns its columns, compiling and
// caching them on first use.
func (c *Core) columnsFromSet(cluster string, ts *typeSet, gvr resources.GVR) (resources.ResourceType, []resources.ColumnDef, error) {
	rt, ok := ts.byGVR[gvr]
	if !ok {
		return resources.ResourceType{}, nil, apierr.New(apierr.NotFound, "resource type %s not found on cluster %q", gvrString(gvr), cluster)
	}
	c.typesMu.Lock()
	ct := c.types[cluster]
	if ct != nil && ct.set == ts {
		if cols, ok := ct.cols[gvr]; ok {
			c.typesMu.Unlock()
			return rt, cols, nil
		}
	}
	c.typesMu.Unlock()

	gk := schema.GroupKind{Group: gvr.Group, Kind: rt.Kind}
	cols := resources.ColumnsFor(gk, gvr.Version, ts.crds[gk])

	c.typesMu.Lock()
	if ct != nil && ct.set == ts {
		if cached, ok := ct.cols[gvr]; ok {
			cols = cached // a concurrent caller won
		} else {
			ct.cols[gvr] = cols
		}
	}
	c.typesMu.Unlock()
	return rt, cols, nil
}

// headerSignature is what the hub renders as headers for a type.
func headerSignature(namespaced bool, cols []resources.ColumnDef) []string {
	sig := []string{"Name"}
	if namespaced {
		sig = append(sig, "Namespace")
	}
	for _, col := range cols {
		sig = append(sig, col.Header.Name+"\x00"+col.Header.Type)
	}
	return sig
}

func gvrString(g resources.GVR) string {
	if g.Group == "" {
		return g.Version + "/" + g.Resource
	}
	return g.Group + "/" + g.Version + "/" + g.Resource
}
