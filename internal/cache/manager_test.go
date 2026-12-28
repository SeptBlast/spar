package cache

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	metadatafake "k8s.io/client-go/metadata/fake"
	k8stesting "k8s.io/client-go/testing"
	toolscache "k8s.io/client-go/tools/cache"
	testingclock "k8s.io/utils/clock/testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/resources"
)

var (
	cmGVR     = resources.GVR{Version: "v1", Resource: "configmaps"}
	secretGVR = resources.GVR{Version: "v1", Resource: "secrets"}
)

type fixture struct {
	mgr   *Manager
	clk   *testingclock.FakeClock
	dyn   *dynamicfake.FakeDynamicClient
	meta  *metadatafake.FakeMetadataClient
	conns map[string]*cluster.Conn
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	cm := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": map[string]any{
			"name":          "cm1",
			"namespace":     "default",
			"managedFields": []any{map[string]any{"manager": "kubectl"}},
		},
		"data": map[string]any{"k": "v"},
	}}
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{
			cmGVR.ToSchema():     "ConfigMapList",
			secretGVR.ToSchema(): "SecretList",
		}, cm)

	secret := &metav1.PartialObjectMetadata{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{
			Name:          "s1",
			Namespace:     "default",
			ManagedFields: []metav1.ManagedFieldsEntry{{Manager: "kubectl"}},
		},
	}
	scheme := metadatafake.NewTestScheme()
	require.NoError(t, metav1.AddMetaToScheme(scheme))
	meta := metadatafake.NewSimpleMetadataClient(scheme, secret)

	f := &fixture{
		clk:  testingclock.NewFakeClock(time.Now()),
		dyn:  dyn,
		meta: meta,
		conns: map[string]*cluster.Conn{
			"c1": {ID: "c1", Dynamic: dyn, Metadata: meta},
		},
	}
	f.mgr = NewManager(func(id string) (*cluster.Conn, bool) {
		c, ok := f.conns[id]
		return c, ok
	}, Options{Grace: 60 * time.Second, Clock: f.clk})
	t.Cleanup(f.mgr.Shutdown)
	return f
}

func syncCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func cmKey() Key { return Key{Cluster: "c1", GVR: cmGVR, Namespace: "default"} }

func TestAcquireSharesInformer(t *testing.T) {
	f := newFixture(t)
	h1, err := f.mgr.Acquire(syncCtx(t), cmKey())
	require.NoError(t, err)
	h2, err := f.mgr.Acquire(syncCtx(t), cmKey())
	require.NoError(t, err)
	require.Equal(t, 1, f.mgr.ActiveCount())
	require.Same(t, h1.Store(), h2.Store())
	require.Len(t, h1.Store().List(), 1)
}

func TestConcurrentAcquireSharesInformer(t *testing.T) {
	f := newFixture(t)
	var wg sync.WaitGroup
	handles := make([]*Handle, 8)
	errs := make([]error, 8)
	for i := range handles {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			handles[i], errs[i] = f.mgr.Acquire(syncCtx(t), cmKey())
		}(i)
	}
	wg.Wait()
	for i := range handles {
		require.NoError(t, errs[i])
		require.Len(t, handles[i].Store().List(), 1)
	}
	require.Equal(t, 1, f.mgr.ActiveCount())
}

func TestStoreObjectsAreStripped(t *testing.T) {
	f := newFixture(t)
	h, err := f.mgr.Acquire(syncCtx(t), cmKey())
	require.NoError(t, err)
	obj := h.Store().List()[0].(*unstructured.Unstructured)
	require.Nil(t, obj.GetManagedFields())
}

func TestReleaseStartsGraceThenStops(t *testing.T) {
	f := newFixture(t)
	h, err := f.mgr.Acquire(syncCtx(t), cmKey())
	require.NoError(t, err)
	h.Release()
	f.clk.Step(59 * time.Second)
	time.Sleep(20 * time.Millisecond)
	require.Equal(t, 1, f.mgr.ActiveCount())
	f.clk.Step(2 * time.Second)
	require.Eventually(t, func() bool { return f.mgr.ActiveCount() == 0 }, 2*time.Second, 5*time.Millisecond)
}

func TestReleaseIsIdempotent(t *testing.T) {
	f := newFixture(t)
	h1, err := f.mgr.Acquire(syncCtx(t), cmKey())
	require.NoError(t, err)
	h2, err := f.mgr.Acquire(syncCtx(t), cmKey())
	require.NoError(t, err)
	h1.Release()
	h1.Release() // must not drop h2's reference
	f.clk.Step(61 * time.Second)
	time.Sleep(20 * time.Millisecond)
	require.Equal(t, 1, f.mgr.ActiveCount())
	h2.Release()
	f.clk.Step(61 * time.Second)
	require.Eventually(t, func() bool { return f.mgr.ActiveCount() == 0 }, 2*time.Second, 5*time.Millisecond)
}

func TestReacquireWithinGraceCancelsTimer(t *testing.T) {
	f := newFixture(t)
	h1, err := f.mgr.Acquire(syncCtx(t), cmKey())
	require.NoError(t, err)
	store := h1.Store()
	h1.Release()
	f.clk.Step(30 * time.Second)
	h2, err := f.mgr.Acquire(syncCtx(t), cmKey())
	require.NoError(t, err)
	require.Same(t, store, h2.Store(), "re-acquire within grace must reuse the informer")
	f.clk.Step(61 * time.Second)
	time.Sleep(20 * time.Millisecond)
	require.Equal(t, 1, f.mgr.ActiveCount())

	h2.Release()
	f.clk.Step(61 * time.Second)
	require.Eventually(t, func() bool { return f.mgr.ActiveCount() == 0 }, 2*time.Second, 5*time.Millisecond)
}

func TestSecretsUseMetadataInformer(t *testing.T) {
	f := newFixture(t)
	h, err := f.mgr.Acquire(syncCtx(t), Key{Cluster: "c1", GVR: secretGVR, Namespace: "default"})
	require.NoError(t, err)
	items := h.Store().List()
	require.Len(t, items, 1)
	p, ok := items[0].(*metav1.PartialObjectMetadata)
	require.True(t, ok, "expected *metav1.PartialObjectMetadata, got %T", items[0])
	require.Equal(t, "s1", p.Name)
	require.Nil(t, p.ManagedFields)
	for _, a := range f.dyn.Actions() {
		require.NotEqual(t, "secrets", a.GetResource().Resource, "secrets must not be fetched via the dynamic client")
	}
}

func TestAcquireUnknownClusterIsUnreachable(t *testing.T) {
	f := newFixture(t)
	_, err := f.mgr.Acquire(syncCtx(t), Key{Cluster: "nope", GVR: cmGVR})
	var ae *apierr.Error
	require.True(t, errors.As(err, &ae), "want *apierr.Error, got %v", err)
	require.Equal(t, apierr.Unreachable, ae.Code)
	require.Equal(t, 0, f.mgr.ActiveCount())
}

func TestAcquireForbiddenMapsWatchError(t *testing.T) {
	f := newFixture(t)
	f.dyn.PrependReactor("list", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, "", errors.New("rbac"))
	})
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err := f.mgr.Acquire(ctx, cmKey())
	var ae *apierr.Error
	require.True(t, errors.As(err, &ae), "want *apierr.Error, got %v", err)
	require.Equal(t, apierr.Forbidden, ae.Code)

	// The failed acquire released its reference: the entry is in grace.
	f.clk.Step(61 * time.Second)
	require.Eventually(t, func() bool { return f.mgr.ActiveCount() == 0 }, 2*time.Second, 5*time.Millisecond)
}

func TestAddHandlerReceivesEventsAndRemoves(t *testing.T) {
	f := newFixture(t)
	h, err := f.mgr.Acquire(syncCtx(t), cmKey())
	require.NoError(t, err)
	var adds atomic.Int32
	remove := h.AddHandler(toolscache.ResourceEventHandlerFuncs{
		AddFunc: func(any) { adds.Add(1) },
	})
	require.Eventually(t, func() bool { return adds.Load() == 1 }, 2*time.Second, 5*time.Millisecond)
	remove()
	remove() // idempotent
}

func TestShutdownStopsAllAndRejectsAcquire(t *testing.T) {
	f := newFixture(t)
	_, err := f.mgr.Acquire(syncCtx(t), cmKey())
	require.NoError(t, err)
	f.mgr.Shutdown()
	require.Equal(t, 0, f.mgr.ActiveCount())
	_, err = f.mgr.Acquire(syncCtx(t), cmKey())
	var ae *apierr.Error
	require.True(t, errors.As(err, &ae))
	require.Equal(t, apierr.Internal, ae.Code)
	f.mgr.Shutdown() // idempotent
}

func TestAcquireRecordsSyncTiming(t *testing.T) {
	f := newFixture(t)
	ctx := WithSSAR(context.Background(), 42*time.Millisecond)
	h, err := f.mgr.Acquire(ctx, Key{Cluster: "c1", GVR: cmGVR})
	require.NoError(t, err)
	defer h.Release()

	ts := f.mgr.Timings()
	require.Len(t, ts, 1)
	st := ts[0]
	require.Equal(t, "c1", st.Cluster)
	require.Equal(t, "/v1, Resource=configmaps", st.GVR)
	require.Equal(t, "", st.Scope)
	require.Equal(t, int64(42), st.SSAR)
	require.Equal(t, int64(1), st.Objects)
	require.Equal(t, 1, st.Pages)
	require.False(t, st.WatchList)
	require.GreaterOrEqual(t, st.Synced, st.FirstList)

	// A second Acquire of the warm informer records nothing new.
	h2, err := f.mgr.Acquire(context.Background(), Key{Cluster: "c1", GVR: cmGVR})
	require.NoError(t, err)
	h2.Release()
	require.Len(t, f.mgr.Timings(), 1)
}

func TestTimingLogKeepsLast50(t *testing.T) {
	var l timingLog
	for i := range maxTimings + 7 {
		l.add(SyncTiming{Objects: int64(i)})
	}
	got := l.list()
	require.Len(t, got, maxTimings)
	require.Equal(t, int64(7), got[0].Objects)
	require.Equal(t, int64(maxTimings+6), got[maxTimings-1].Objects)
}

// A 403 is reported with the GVR and the connection, and the informer is
// not stopped by it (the cluster stays connected, degraded).
func TestForbiddenReportsGVR(t *testing.T) {
	f := newFixture(t)
	f.dyn.PrependReactor("list", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, "", errors.New("rbac"))
	})
	denied := make(chan resources.GVR, 8)
	m := NewManager(func(id string) (*cluster.Conn, bool) { c, ok := f.conns[id]; return c, ok },
		Options{OnForbidden: func(id string, c *cluster.Conn, gvr resources.GVR, err error) {
			if id == "c1" && c == f.conns["c1"] {
				denied <- gvr
			}
		}})
	t.Cleanup(m.Shutdown)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err := m.Acquire(ctx, cmKey())
	require.Error(t, err)
	select {
	case g := <-denied:
		require.Equal(t, cmKey().GVR, g)
	case <-time.After(5 * time.Second):
		t.Fatal("no forbidden report")
	}
}

// A 401 stops the informer for good (not merely records the error) and is
// reported once with the connection the informer was built on.
func TestUnauthorizedStopsInformerAndReportsConn(t *testing.T) {
	f := newFixture(t)
	// The LIST waits until the test holds the entry, so it cannot be gone
	// from the map before we look.
	hold := make(chan struct{})
	f.dyn.PrependReactor("list", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		select {
		case <-hold:
		case <-t.Context().Done():
		case <-time.After(10 * time.Second):
			t.Error("LIST reactor: hold was never closed")
		}
		return true, nil, apierrors.NewUnauthorized("expired")
	})
	type report struct {
		cluster string
		conn    *cluster.Conn
	}
	reports := make(chan report, 8)
	m := NewManager(func(id string) (*cluster.Conn, bool) { c, ok := f.conns[id]; return c, ok },
		Options{OnAuthError: func(id string, c *cluster.Conn, err error) { reports <- report{id, c} }})
	t.Cleanup(m.Shutdown)

	acquired := make(chan error, 1)
	go func() { _, err := m.Acquire(syncCtx(t), cmKey()); acquired <- err }()
	var e *entry
	require.Eventually(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		e = m.entries[cmKey()]
		return e != nil
	}, 5*time.Second, time.Millisecond)
	close(hold)

	select {
	case r := <-reports:
		require.Equal(t, "c1", r.cluster)
		require.Same(t, f.conns["c1"], r.conn)
	case <-time.After(5 * time.Second):
		t.Fatal("no auth report")
	}
	select {
	case err := <-acquired:
		require.Error(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("Acquire did not return after the 401")
	}
	require.Eventually(t, e.inf.IsStopped, 5*time.Second, time.Millisecond, "informer still running")
	require.Zero(t, m.ActiveCount())
}

func TestStopClusterOnlyStopsThatConn(t *testing.T) {
	f := newFixture(t)
	h, err := f.mgr.Acquire(syncCtx(t), cmKey())
	require.NoError(t, err)
	defer h.Release()
	f.mgr.StopCluster("c1", &cluster.Conn{}) // some other connection
	require.Equal(t, 1, f.mgr.ActiveCount())
	f.mgr.StopCluster("c1", f.conns["c1"])
	require.Zero(t, f.mgr.ActiveCount())
}

// A forbidden LIST fails the waiting Acquire long before its deadline.
func TestAcquireForbiddenReturnsPromptly(t *testing.T) {
	for name, k := range map[string]Key{"dynamic": cmKey(), "secrets": {Cluster: "c1", GVR: secretGVR}} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			deny := func(a k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, apierrors.NewForbidden(a.GetResource().GroupResource(), "", errors.New("rbac"))
			}
			f.dyn.PrependReactor("list", "*", deny)
			f.meta.PrependReactor("list", "*", deny)
			ctx := syncCtx(t)
			for range 2 { // the second finds the entry already denied
				_, err := f.mgr.Acquire(ctx, k)
				require.Equal(t, apierr.Forbidden, apierr.As(err).Code, "%v", err)
				require.NoError(t, ctx.Err(), "Acquire waited out its context")
			}
			// Both failed acquires released their reference.
			f.clk.Step(61 * time.Second)
			require.Eventually(t, func() bool { return f.mgr.ActiveCount() == 0 }, 2*time.Second, 5*time.Millisecond)
		})
	}
}

func TestAcquireRebuildsInformerAfterConnChange(t *testing.T) {
	f := newFixture(t)
	old, err := f.mgr.Acquire(syncCtx(t), cmKey())
	require.NoError(t, err)

	other := newFixture(t).conns["c1"]
	require.NoError(t, other.Dynamic.Resource(cmGVR.ToSchema()).Namespace("default").
		Delete(t.Context(), "cm1", metav1.DeleteOptions{}))
	f.conns["c1"] = other

	_, ok := f.mgr.Peek(cmKey(), "default/cm1")
	require.False(t, ok, "Peek must not serve the old connection's objects")

	h, err := f.mgr.Acquire(syncCtx(t), cmKey())
	require.NoError(t, err)
	require.Same(t, other, h.Conn())
	require.Empty(t, h.Store().List())
	require.Equal(t, 1, f.mgr.ActiveCount())
	old.Release() // a handle of the stopped informer must not release the new one
	f.clk.Step(61 * time.Second)
	require.Equal(t, 1, f.mgr.ActiveCount())

	// No current connection: nothing stale is served.
	delete(f.conns, "c1")
	_, err = f.mgr.Acquire(syncCtx(t), cmKey())
	require.Equal(t, apierr.Unreachable, apierr.As(err).Code)
	require.Zero(t, f.mgr.ActiveCount())
}
