package stream

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	authv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	testingclock "k8s.io/utils/clock/testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cache"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/resources"
)

var podGVR = resources.GVR{Version: "v1", Resource: "pods"}

const batch = 150 * time.Millisecond

// recorder captures emitted events.
type recorder struct {
	mu  sync.Mutex
	evs []event.Event
}

func (r *recorder) emit(e event.Event) {
	r.mu.Lock()
	r.evs = append(r.evs, e)
	r.mu.Unlock()
}

// of returns the events for sub, optionally filtered to one type.
func (r *recorder) of(sub, typ string) []event.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []event.Event
	for _, e := range r.evs {
		if e.SubID == sub && (typ == "" || e.Type == typ) {
			out = append(out, e)
		}
	}
	return out
}

func pod(name, ns string, lbls map[string]string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata": map[string]any{
			"name":              name,
			"namespace":         ns,
			"uid":               "uid-" + ns + "-" + name,
			"creationTimestamp": "2026-10-20T10:00:00Z",
		},
		"status": map[string]any{"phase": "Running"},
	}}
	u.SetLabels(lbls)
	return u
}

func ssar(allow bool) *kubefake.Clientset {
	c := kubefake.NewSimpleClientset()
	c.PrependReactor("create", "selfsubjectaccessreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		r := a.(k8stesting.CreateAction).GetObject().(*authv1.SelfSubjectAccessReview).DeepCopy()
		r.Status.Allowed = allow
		return true, r, nil
	})
	return c
}

type hubFixture struct {
	t     *testing.T
	clk   *testingclock.FakeClock
	mgr   *cache.Manager
	hub   *Hub
	rec   *recorder
	dyn   map[string]*dynamicfake.FakeDynamicClient
	kube  map[string]kubernetes.Interface
	grace time.Duration
}

func newHubFixture(t *testing.T, limit int, clusters map[string][]runtime.Object) *hubFixture {
	t.Helper()
	f := &hubFixture{
		t:     t,
		clk:   testingclock.NewFakeClock(time.Now()),
		rec:   &recorder{},
		dyn:   map[string]*dynamicfake.FakeDynamicClient{},
		kube:  map[string]kubernetes.Interface{},
		grace: 10 * time.Second,
	}
	conns := map[string]*cluster.Conn{}
	for id, objs := range clusters {
		d := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
			map[schema.GroupVersionResource]string{podGVR.ToSchema(): "PodList"}, objs...)
		f.dyn[id] = d
		f.kube[id] = ssar(true)
		conns[id] = &cluster.Conn{ID: id, Dynamic: d}
	}
	f.mgr = cache.NewManager(func(id string) (*cluster.Conn, bool) {
		c, ok := conns[id]
		return c, ok
	}, cache.Options{Grace: f.grace, Clock: f.clk})
	cols := func(string, resources.GVR) (resources.ResourceType, []resources.ColumnDef, error) {
		return resources.ResourceType{GVR: podGVR, Kind: "Pod", Namespaced: true},
			resources.ColumnsFor(schema.GroupKind{Kind: "Pod"}, "v1", nil), nil
	}
	kube := func(id string) (kubernetes.Interface, bool) {
		k, ok := f.kube[id]
		return k, ok
	}
	f.hub = NewHub(f.mgr, cols, kube, f.rec.emit, HubOptions{Batch: batch, QueueLimit: limit, Clock: f.clk})
	t.Cleanup(func() {
		f.hub.Close()
		f.mgr.Shutdown()
	})
	return f
}

func (f *hubFixture) ctx() context.Context {
	ctx, cancel := context.WithTimeout(f.t.Context(), 5*time.Second)
	f.t.Cleanup(cancel)
	return ctx
}

// waitWatching waits until the cluster's informers have opened their watch,
// so that later mutations are delivered by the fake client.
func (f *hubFixture) waitWatching(id string) {
	f.t.Helper()
	require.Eventually(f.t, func() bool {
		for _, a := range f.dyn[id].Actions() {
			if a.GetVerb() == "watch" {
				return true
			}
		}
		return false
	}, 5*time.Second, 2*time.Millisecond)
	time.Sleep(20 * time.Millisecond)
}

func (f *hubFixture) pods(id string) interface {
	Create(context.Context, *unstructured.Unstructured, metav1.CreateOptions, ...string) (*unstructured.Unstructured, error)
	Update(context.Context, *unstructured.Unstructured, metav1.UpdateOptions, ...string) (*unstructured.Unstructured, error)
	Get(context.Context, string, metav1.GetOptions, ...string) (*unstructured.Unstructured, error)
	Delete(context.Context, string, metav1.DeleteOptions, ...string) error
} {
	return f.dyn[id].Resource(podGVR.ToSchema()).Namespace("default")
}

func (f *hubFixture) relabel(id, name string, lbls map[string]string) {
	f.t.Helper()
	p, err := f.pods(id).Get(context.Background(), name, metav1.GetOptions{})
	require.NoError(f.t, err)
	p.SetLabels(lbls)
	_, err = f.pods(id).Update(context.Background(), p, metav1.UpdateOptions{})
	require.NoError(f.t, err)
}

// sub returns the live subscription (test access to internals).
func (f *hubFixture) sub(id string) *subscription {
	f.hub.mu.Lock()
	defer f.hub.mu.Unlock()
	return f.hub.subs[id]
}

// waitPending waits until the subscription's coalescer holds a row for key
// satisfying ok.
func (f *hubFixture) waitPending(id, key string, ok func(Row) bool) {
	f.t.Helper()
	s := f.sub(id)
	require.NotNil(f.t, s)
	require.Eventually(f.t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		p, found := s.co.pending[key]
		return found && ok(p.row)
	}, 5*time.Second, 2*time.Millisecond)
}

func (f *hubFixture) tick() { f.clk.Step(batch) }

// flushTick advances the clock one window and waits until subscription id's
// loop has fully processed that tick, so anything it would emit is recorded.
func (f *hubFixture) flushTick(id string) {
	f.t.Helper()
	s := f.sub(id)
	require.NotNil(f.t, s)
	n := s.flushes.Load()
	f.clk.Step(batch)
	require.Eventually(f.t, func() bool { return s.flushes.Load() > n }, 5*time.Second, time.Millisecond)
}

// waitHandled waits until subscription id's informer callbacks have returned
// at least n times (initial-list replays included).
func (f *hubFixture) waitHandled(id string, n uint64) {
	f.t.Helper()
	s := f.sub(id)
	require.NotNil(f.t, s)
	require.Eventually(f.t, func() bool { return s.handled.Load() >= n }, 5*time.Second, time.Millisecond,
		"handled %d events, want %d", s.handled.Load(), n)
}

func rowKeys(rows []Row) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Key
	}
	return out
}

func threePods() []runtime.Object {
	return []runtime.Object{
		pod("c", "default", map[string]string{"app": "web"}),
		pod("a", "default", map[string]string{"app": "web"}),
		pod("b", "default", map[string]string{"app": "db"}),
	}
}

func TestSubscribeEmitsSnapshotThenBatchedDelta(t *testing.T) {
	f := newHubFixture(t, 2000, map[string][]runtime.Object{"c1": threePods()})
	id, err := f.hub.Subscribe(f.ctx(), Query{Clusters: []string{"c1"}, GVR: podGVR})
	require.NoError(t, err)

	snaps := f.rec.of(id, "snapshot")
	require.Len(t, snaps, 1)
	rows := snaps[0].Rows.([]Row)
	require.Equal(t, []string{"c1/uid-default-a", "c1/uid-default-b", "c1/uid-default-c"}, rowKeys(rows))
	cols := snaps[0].Columns.([]resources.ColumnHeader)
	require.GreaterOrEqual(t, len(cols), 2)
	require.Equal(t, "Name", cols[0].Name)
	require.Equal(t, "Namespace", cols[1].Name)
	for _, c := range cols {
		require.NotEqual(t, "Age", c.Name)
	}
	require.Len(t, rows[0].Cells, len(cols)-2)

	f.waitWatching("c1")
	for i := range 50 {
		f.relabel("c1", []string{"a", "b", "c"}[i%3], map[string]string{"gen": fmt.Sprint(i)})
	}
	f.waitPending(id, "c1/uid-default-b", func(r Row) bool { return r.Labels["gen"] == "49" })
	f.waitPending(id, "c1/uid-default-a", func(r Row) bool { return r.Labels["gen"] == "48" })
	f.waitPending(id, "c1/uid-default-c", func(r Row) bool { return r.Labels["gen"] == "47" })
	f.waitHandled(id, 3+50) // initial-list replay plus every update
	require.Empty(t, f.rec.of(id, "delta"), "no delta before the window closes")

	f.flushTick(id)
	f.flushTick(id)
	deltas := f.rec.of(id, "delta")
	require.Len(t, deltas, 1)
	d := deltas[0]
	require.Empty(t, d.Added)
	require.Empty(t, d.Removed)
	require.Len(t, d.Updated.([]Row), 3)

	// Snapshot always precedes deltas.
	all := f.rec.of(id, "")
	require.Equal(t, "snapshot", all[0].Type)
}

func TestInitialListAddsAreNotRedelivered(t *testing.T) {
	f := newHubFixture(t, 2000, map[string][]runtime.Object{"c1": threePods()})
	q := Query{Clusters: []string{"c1"}, GVR: podGVR}
	id1, err := f.hub.Subscribe(f.ctx(), q)
	require.NoError(t, err)
	// The second subscription joins an already-running informer, whose
	// handler registration replays the store as initial-list adds.
	id2, err := f.hub.Subscribe(f.ctx(), q)
	require.NoError(t, err)
	require.Equal(t, 1, f.mgr.ActiveCount())
	for _, id := range []string{id1, id2} {
		f.waitHandled(id, 3) // the initial-list replay has been delivered
		f.flushTick(id)
		require.Len(t, f.rec.of(id, "snapshot"), 1)
		require.Empty(t, f.rec.of(id, "delta"), "sub %s", id)
	}
}

func TestDeltaAddAndRemove(t *testing.T) {
	f := newHubFixture(t, 2000, map[string][]runtime.Object{"c1": threePods()})
	id, err := f.hub.Subscribe(f.ctx(), Query{Clusters: []string{"c1"}, GVR: podGVR})
	require.NoError(t, err)
	f.waitWatching("c1")

	_, err = f.pods("c1").Create(context.Background(), pod("d", "default", nil), metav1.CreateOptions{})
	require.NoError(t, err)
	require.NoError(t, f.pods("c1").Delete(context.Background(), "a", metav1.DeleteOptions{}))
	f.waitPending(id, "c1/uid-default-d", func(Row) bool { return true })
	f.waitPending(id, "c1/uid-default-a", func(Row) bool { return true })
	f.tick()
	require.Eventually(t, func() bool { return len(f.rec.of(id, "delta")) == 1 }, 2*time.Second, 2*time.Millisecond)
	d := f.rec.of(id, "delta")[0]
	require.Equal(t, []string{"c1/uid-default-d"}, rowKeys(d.Added.([]Row)))
	require.Equal(t, []string{"c1/uid-default-a"}, d.Removed)
}

func TestDeltaRespectsFilter(t *testing.T) {
	f := newHubFixture(t, 2000, map[string][]runtime.Object{"c1": threePods()})
	id, err := f.hub.Subscribe(f.ctx(), Query{Clusters: []string{"c1"}, GVR: podGVR, LabelSelector: "app=web"})
	require.NoError(t, err)
	require.Equal(t, []string{"c1/uid-default-a", "c1/uid-default-c"},
		rowKeys(f.rec.of(id, "snapshot")[0].Rows.([]Row)))

	f.waitWatching("c1")
	// b stays outside the selector: never emitted.
	f.relabel("c1", "b", map[string]string{"app": "db", "x": "1"})
	// a changes but still matches.
	f.relabel("c1", "a", map[string]string{"app": "web", "x": "1"})
	f.waitPending(id, "c1/uid-default-a", func(r Row) bool { return r.Labels["x"] == "1" })
	f.tick()
	require.Eventually(t, func() bool { return len(f.rec.of(id, "delta")) == 1 }, 2*time.Second, 2*time.Millisecond)
	d := f.rec.of(id, "delta")[0]
	require.Equal(t, []string{"c1/uid-default-a"}, rowKeys(d.Updated.([]Row)))
	require.Empty(t, d.Added)
	require.Empty(t, d.Removed)

	// c leaves the selector: removed. b enters it: added.
	f.relabel("c1", "c", map[string]string{"app": "other"})
	f.relabel("c1", "b", map[string]string{"app": "web"})
	f.waitPending(id, "c1/uid-default-c", func(Row) bool { return true })
	f.waitPending(id, "c1/uid-default-b", func(Row) bool { return true })
	f.tick()
	require.Eventually(t, func() bool { return len(f.rec.of(id, "delta")) == 2 }, 2*time.Second, 2*time.Millisecond)
	d = f.rec.of(id, "delta")[1]
	require.Equal(t, []string{"c1/uid-default-b"}, rowKeys(d.Added.([]Row)))
	require.Equal(t, []string{"c1/uid-default-c"}, d.Removed)
}

func TestOverflowEmitsResync(t *testing.T) {
	f := newHubFixture(t, 5, map[string][]runtime.Object{"c1": threePods()})
	id, err := f.hub.Subscribe(f.ctx(), Query{Clusters: []string{"c1"}, GVR: podGVR})
	require.NoError(t, err)
	f.waitWatching("c1")

	for i := range 10 {
		_, err := f.pods("c1").Create(context.Background(), pod(fmt.Sprintf("n%02d", i), "default", nil), metav1.CreateOptions{})
		require.NoError(t, err)
	}
	s := f.sub(id)
	require.Eventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.co.overflow
	}, 5*time.Second, 2*time.Millisecond)
	// Every creation has reached the store and the handler.
	f.waitHandled(id, 3+10)

	f.flushTick(id)
	require.Len(t, f.rec.of(id, "resync"), 1)
	r := f.rec.of(id, "resync")[0]
	require.Len(t, r.Rows.([]Row), 13)
	require.NotEmpty(t, r.Columns)
	f.flushTick(id)
	require.Len(t, f.rec.of(id, "resync"), 1)
	for _, d := range f.rec.of(id, "delta") {
		require.Empty(t, d.Added, "rows already in the resync must not be re-added")
	}
}

func TestMultiClusterMergedWithClusterKey(t *testing.T) {
	f := newHubFixture(t, 2000, map[string][]runtime.Object{
		"c1": {pod("a", "default", nil)},
		"c2": {pod("a", "default", nil), pod("b", "kube-system", nil)},
	})
	id, err := f.hub.Subscribe(f.ctx(), Query{Clusters: []string{"c1", "c2"}, GVR: podGVR})
	require.NoError(t, err)
	require.Equal(t, 2, f.mgr.ActiveCount())
	rows := f.rec.of(id, "snapshot")[0].Rows.([]Row)
	// Sorted by namespace then name.
	require.Equal(t, []string{"c1/uid-default-a", "c2/uid-default-a", "c2/uid-kube-system-b"}, rowKeys(rows))
	require.Equal(t, "c2", rows[2].Cluster)
}

func TestUnsubscribeReleasesHandles(t *testing.T) {
	f := newHubFixture(t, 2000, map[string][]runtime.Object{"c1": threePods(), "c2": nil})
	id, err := f.hub.Subscribe(f.ctx(), Query{Clusters: []string{"c1", "c2"}, GVR: podGVR})
	require.NoError(t, err)
	require.Equal(t, 1, f.hub.Count())
	require.Equal(t, 2, f.mgr.ActiveCount())

	require.NoError(t, f.hub.Unsubscribe(id))
	require.Equal(t, 0, f.hub.Count())
	f.clk.Step(f.grace + time.Second)
	require.Eventually(t, func() bool { return f.mgr.ActiveCount() == 0 }, 2*time.Second, 2*time.Millisecond)

	var ae *apierr.Error
	require.True(t, errors.As(f.hub.Unsubscribe(id), &ae))
	require.Equal(t, apierr.NotFound, ae.Code)
}

func TestUnsubscribeStopsEvents(t *testing.T) {
	f := newHubFixture(t, 2000, map[string][]runtime.Object{"c1": threePods()})
	q := Query{Clusters: []string{"c1"}, GVR: podGVR}
	id, err := f.hub.Subscribe(f.ctx(), q)
	require.NoError(t, err)
	keep, err := f.hub.Subscribe(f.ctx(), q)
	require.NoError(t, err)
	require.NoError(t, f.hub.Unsubscribe(id))
	f.waitWatching("c1")
	f.relabel("c1", "a", map[string]string{"x": "1"})
	f.waitPending(keep, "c1/uid-default-a", func(r Row) bool { return r.Labels["x"] == "1" })
	f.tick()
	require.Eventually(t, func() bool { return len(f.rec.of(keep, "delta")) == 1 }, 2*time.Second, 2*time.Millisecond)
	require.Empty(t, f.rec.of(id, "delta"))
}

func TestObjectSubscriptionEmitsDeleted(t *testing.T) {
	f := newHubFixture(t, 2000, map[string][]runtime.Object{"c1": threePods()})
	ref := ObjectRef{Cluster: "c1", GVR: podGVR, Namespace: "default", Name: "a"}
	id, err := f.hub.SubscribeObject(f.ctx(), ref)
	require.NoError(t, err)
	objs := f.rec.of(id, "object")
	require.Len(t, objs, 1)
	require.Equal(t, "a", objs[0].Object["metadata"].(map[string]any)["name"])

	f.waitWatching("c1")
	f.relabel("c1", "b", map[string]string{"x": "1"}) // other object: ignored
	f.relabel("c1", "a", map[string]string{"x": "1"})
	require.Eventually(t, func() bool { return len(f.rec.of(id, "object")) == 2 }, 2*time.Second, 2*time.Millisecond)
	md := f.rec.of(id, "object")[1].Object["metadata"].(map[string]any)
	require.Equal(t, map[string]any{"x": "1"}, md["labels"])

	require.NoError(t, f.pods("c1").Delete(context.Background(), "a", metav1.DeleteOptions{}))
	require.Eventually(t, func() bool { return len(f.rec.of(id, "object-deleted")) == 1 }, 2*time.Second, 2*time.Millisecond)
	require.Nil(t, f.rec.of(id, "object-deleted")[0].Object)
	// Initial-list replay (3) + update b + update a + delete a.
	f.waitHandled(id, 3+3)
	require.Len(t, f.rec.of(id, "object"), 2)

	require.NoError(t, f.hub.Unsubscribe(id))
	require.Equal(t, 0, f.hub.Count())
}

func TestObjectSubscriptionMissingIsNotFound(t *testing.T) {
	f := newHubFixture(t, 2000, map[string][]runtime.Object{"c1": threePods()})
	_, err := f.hub.SubscribeObject(f.ctx(), ObjectRef{Cluster: "c1", GVR: podGVR, Namespace: "default", Name: "zz"})
	var ae *apierr.Error
	require.True(t, errors.As(err, &ae))
	require.Equal(t, apierr.NotFound, ae.Code)
	require.Equal(t, 0, f.hub.Count())
}

func TestSubscribeObjectForbiddenStartsNoInformer(t *testing.T) {
	for _, tc := range []struct {
		name      string
		namespace string
	}{{"namespaced object", "default"}, {"all namespaces", ""}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newHubFixture(t, 2000, map[string][]runtime.Object{"c1": threePods()})
			f.kube["c1"] = ssar(false)
			_, err := f.hub.SubscribeObject(f.ctx(), ObjectRef{Cluster: "c1", GVR: podGVR, Namespace: tc.namespace, Name: "a"})
			var ae *apierr.Error
			require.True(t, errors.As(err, &ae), "err = %v", err)
			require.Equal(t, apierr.Forbidden, ae.Code)
			require.Equal(t, 0, f.hub.Count())
			require.Equal(t, 0, f.mgr.ActiveCount())
			require.Empty(t, f.dyn["c1"].Actions())
		})
	}
}

func TestSubscriptionCap(t *testing.T) {
	f := newHubFixture(t, 2000, map[string][]runtime.Object{"c1": threePods()})
	q := Query{Clusters: []string{"c1"}, GVR: podGVR}
	ref := ObjectRef{Cluster: "c1", GVR: podGVR, Namespace: "default", Name: "a"}
	requireFull := func(err error) {
		t.Helper()
		var ae *apierr.Error
		require.True(t, errors.As(err, &ae), "err = %v", err)
		require.Equal(t, apierr.Invalid, ae.Code)
		require.Equal(t, "too many subscriptions", ae.Message)
	}

	// Failed subscribes must not use up slots.
	for range DefaultMaxSubscriptions + 1 {
		_, err := f.hub.SubscribeObject(f.ctx(), ObjectRef{Cluster: "c1", GVR: podGVR, Namespace: "default", Name: "zz"})
		var ae *apierr.Error
		require.True(t, errors.As(err, &ae))
		require.Equal(t, apierr.NotFound, ae.Code)
	}

	var last string
	for range DefaultMaxSubscriptions {
		id, err := f.hub.SubscribeObject(f.ctx(), ref)
		require.NoError(t, err)
		last = id
	}
	_, err := f.hub.Subscribe(f.ctx(), q)
	requireFull(err)
	_, err = f.hub.SubscribeObject(f.ctx(), ref)
	requireFull(err)
	require.Equal(t, DefaultMaxSubscriptions, f.hub.Count())

	require.NoError(t, f.hub.Unsubscribe(last))
	_, err = f.hub.Subscribe(f.ctx(), q)
	require.NoError(t, err)
}

func TestSubscribeForbiddenScopePropagates(t *testing.T) {
	f := newHubFixture(t, 2000, map[string][]runtime.Object{"c1": threePods(), "c2": threePods()})
	f.kube["c2"] = ssar(false)
	_, err := f.hub.Subscribe(f.ctx(), Query{Clusters: []string{"c1", "c2"}, GVR: podGVR})
	var ae *apierr.Error
	require.True(t, errors.As(err, &ae), "err = %v", err)
	require.Equal(t, apierr.Forbidden, ae.Code)
	require.Equal(t, 0, f.hub.Count())
	// Whatever was acquired for c1 was released again.
	f.clk.Step(f.grace + time.Second)
	require.Eventually(t, func() bool { return f.mgr.ActiveCount() == 0 }, 2*time.Second, 2*time.Millisecond)
}

func TestSubscribeInvalidSelector(t *testing.T) {
	f := newHubFixture(t, 2000, map[string][]runtime.Object{"c1": threePods()})
	_, err := f.hub.Subscribe(f.ctx(), Query{Clusters: []string{"c1"}, GVR: podGVR, LabelSelector: "a=(("})
	var ae *apierr.Error
	require.True(t, errors.As(err, &ae))
	require.Equal(t, apierr.Invalid, ae.Code)
	require.Equal(t, 0, f.mgr.ActiveCount())
}

func TestCloseStopsAll(t *testing.T) {
	f := newHubFixture(t, 2000, map[string][]runtime.Object{"c1": threePods()})
	_, err := f.hub.Subscribe(f.ctx(), Query{Clusters: []string{"c1"}, GVR: podGVR})
	require.NoError(t, err)
	_, err = f.hub.SubscribeObject(f.ctx(), ObjectRef{Cluster: "c1", GVR: podGVR, Namespace: "default", Name: "a"})
	require.NoError(t, err)
	require.Equal(t, 2, f.hub.Count())
	f.hub.Close()
	require.Equal(t, 0, f.hub.Count())
	_, err = f.hub.Subscribe(f.ctx(), Query{Clusters: []string{"c1"}, GVR: podGVR})
	require.Error(t, err)
}
