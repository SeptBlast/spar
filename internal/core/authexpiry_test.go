package core

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/stream"
)

// authGate makes a fake cluster's configmaps LIST and WATCH fail with err
// once failing is set, and counts the LIST calls. Watches it hands out
// before that are kept so the test can end them and force a re-list.
type authGate struct {
	failing atomic.Bool
	lists   atomic.Int64
	err     error
	watches chan *watch.FakeWatcher
}

func gateConfigMaps(fc *fakeCluster, err error) *authGate {
	g := &authGate{err: err, watches: make(chan *watch.FakeWatcher, 64)}
	fc.dyn.PrependReactor("list", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		g.lists.Add(1)
		if g.failing.Load() {
			return true, nil, g.err
		}
		return false, nil, nil
	})
	fc.dyn.PrependWatchReactor("configmaps", func(k8stesting.Action) (bool, watch.Interface, error) {
		if g.failing.Load() {
			return true, nil, g.err
		}
		w := watch.NewFake()
		g.watches <- w
		return true, w, nil
	})
	return g
}

// trip makes the gate fail and ends every open watch so the reflector
// re-lists, like an API server dropping the stream after the token expired.
func (g *authGate) trip() {
	g.failing.Store(true)
	for {
		select {
		case w := <-g.watches:
			w.Stop()
		default:
			return
		}
	}
}

func (f *fixture) state(id string) cluster.State {
	for _, c := range f.core.clusters.List() {
		if c.ID == id {
			return c.State
		}
	}
	return ""
}

func TestUnauthorizedWatchErrorMarksAuthExpiredAndStopsInformers(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "1"))
	gate := gateConfigMaps(f.clusters["dev"], apierrors.NewUnauthorized("token expired"))
	ctx := context.Background()

	sub, err := f.core.Subscribe(ctx, stream.Query{Clusters: []string{"dev"}, GVR: cmGVR})
	require.NoError(t, err)
	obj, err := f.core.SubscribeObject(ctx, stream.ObjectRef{Cluster: "dev", GVR: cmGVR, Namespace: "default", Name: "cm1"})
	require.NoError(t, err)
	// A subscription on another cluster must be untouched.
	other, err := f.core.Subscribe(ctx, stream.Query{Clusters: []string{"ro"}, GVR: cmGVR})
	require.NoError(t, err)
	require.Positive(t, f.core.cache.ActiveCount())
	before := f.core.cache.ActiveCount()

	gate.trip()

	require.Eventually(t, func() bool { return f.state("dev") == cluster.AuthExpired }, 5*time.Second, 5*time.Millisecond)
	_, ok := f.core.clusters.Get("dev")
	require.False(t, ok, "Conn must be dropped")
	require.Eventually(t, func() bool {
		d, _ := f.core.Debug(ctx)
		// only ro's informers (CRD + configmaps) remain
		return d.ActiveInformers < before && d.Subscriptions == 1
	}, 5*time.Second, 5*time.Millisecond)

	for _, id := range []string{sub, obj} {
		// The hub drops subscriptions before it emits their terminal
		// events, so under load the event can trail the count above.
		var ev event.Event
		require.Eventually(t, func() bool {
			var found bool
			ev, found = f.events.find(func(e event.Event) bool { return e.Type == stream.EventError && e.SubID == id })
			return found
		}, 5*time.Second, 5*time.Millisecond, "sub %s needs a terminal error event", id)
		require.Equal(t, apierr.AuthExpired, ev.Error.Code)
	}
	_, found := f.events.find(func(e event.Event) bool { return e.Type == stream.EventError && e.SubID == other })
	require.False(t, found)

	// The cluster-state event carried auth_expired.
	_, found = f.events.find(func(e event.Event) bool {
		ci, ok := e.Cluster.(*cluster.Info)
		return e.Type == "cluster-state" && ok && ci.ID == "dev" && ci.State == cluster.AuthExpired
	})
	require.True(t, found)

	// No re-list after the mark. The window must outlast the reflector's
	// first backoff, which is 0.8s to 1.6s (the stopped-informer assertion
	// is in the cache package).
	n := gate.lists.Load()
	time.Sleep(1800 * time.Millisecond)
	require.Equal(t, n, gate.lists.Load(), "informers must not list again after auth_expired")

	// Nothing reconnects by itself, and a dropped sub is gone.
	dials := f.dials.Load()
	require.Equal(t, apierr.NotFound, codeOf(t, f.core.Unsubscribe(ctx, sub)))
	_, err = f.core.Subscribe(ctx, stream.Query{Clusters: []string{"dev"}, GVR: cmGVR})
	require.Equal(t, apierr.Unreachable, codeOf(t, err))
	require.Equal(t, dials, f.dials.Load())

	// An explicit connect recovers.
	gate.failing.Store(false)
	require.NoError(t, f.core.ConnectCluster(ctx, "dev"))
	require.Equal(t, cluster.Ready, f.state("dev"))
	_, err = f.core.Subscribe(ctx, stream.Query{Clusters: []string{"dev"}, GVR: cmGVR})
	require.NoError(t, err)
}

func TestForbiddenDoesNotStopCluster(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "1"))
	gate := gateConfigMaps(f.clusters["dev"], apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, "", nil))
	ctx := context.Background()

	pods, err := f.core.Subscribe(ctx, stream.Query{Clusters: []string{"dev"}, GVR: podGVR})
	require.NoError(t, err)
	cms, err := f.core.Subscribe(ctx, stream.Query{Clusters: []string{"dev"}, GVR: cmGVR})
	require.NoError(t, err)
	before := f.core.cache.ActiveCount()

	gate.trip() // configmaps now 403; pods are fine
	// Let the configmaps reflector hit the 403 at least once more.
	n := gate.lists.Load()
	require.Eventually(t, func() bool { return gate.lists.Load() > n }, 5*time.Second, 5*time.Millisecond)

	require.Equal(t, cluster.Ready, f.state("dev"))
	_, ok := f.core.clusters.Get("dev")
	require.True(t, ok)
	require.Equal(t, before, f.core.cache.ActiveCount(), "403 must not stop any informer")
	for _, id := range []string{pods, cms} {
		_, found := f.events.find(func(e event.Event) bool { return e.Type == stream.EventError && e.SubID == id })
		require.False(t, found)
	}
	d, _ := f.core.Debug(ctx)
	require.Equal(t, 2, d.Subscriptions)
}

// A 401 observed by an informer of the previous connection, after the user
// reconnected, must not expire the new connection or stop its informers.
func TestStaleConnAuthErrorLeavesReconnectedClusterAlone(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "1"))
	gate := gateConfigMaps(f.clusters["dev"], apierrors.NewUnauthorized("token expired"))
	ctx := context.Background()

	_, err := f.core.Subscribe(ctx, stream.Query{Clusters: []string{"dev"}, GVR: cmGVR}) // informer on conn A
	require.NoError(t, err)
	a, _ := f.core.clusters.Get("dev")
	f.core.clusters.MarkDegraded("dev", "flaky") // a Degraded cluster is re-dialled by Connect
	require.NoError(t, f.core.ConnectCluster(ctx, "dev"))
	b, _ := f.core.clusters.Get("dev")
	require.NotSame(t, a, b)
	podSub, err := f.core.Subscribe(ctx, stream.Query{Clusters: []string{"dev"}, GVR: podGVR}) // informer on conn B
	require.NoError(t, err)

	gate.trip() // conn A's configmaps informer now sees 401
	n := gate.lists.Load()
	require.Eventually(t, func() bool { return gate.lists.Load() > n }, 5*time.Second, 5*time.Millisecond)
	// Give the handler time to run, then check nothing happened to B.
	time.Sleep(200 * time.Millisecond)

	require.Equal(t, cluster.Ready, f.state("dev"))
	got, ok := f.core.clusters.Get("dev")
	require.True(t, ok)
	require.Same(t, b, got)
	_, found := f.events.find(func(e event.Event) bool { return e.Type == stream.EventError && e.SubID == podSub })
	require.False(t, found)
	require.Positive(t, f.core.cache.ActiveCount(), "conn B's informers must keep running")
}

// If the cluster is dropped while watchCRDs is acquiring the CRD informer,
// the handle must not be kept: a reconnect has to re-watch on a fresh one.
func TestCRDHandleDoesNotSurviveDropDuringAcquire(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.core.afterCRDAcquire = func() {
		conn, _ := f.core.clusters.Get("dev")
		f.core.dropCluster("dev", conn)
	}
	_, err := f.core.ListResourceTypes(ctx, "dev")
	require.NoError(t, err)
	ct := f.core.clusterTypesFor("dev")
	f.core.typesMu.Lock()
	require.Nil(t, ct.handle, "handle acquired on the dropped connection was kept")
	f.core.typesMu.Unlock()

	f.core.afterCRDAcquire = nil
	f.core.invalidate("dev")
	_, err = f.core.ListResourceTypes(ctx, "dev")
	require.NoError(t, err)
	f.core.typesMu.Lock()
	require.NotNil(t, ct.handle, "re-watch after the drop")
	f.core.typesMu.Unlock()
}
