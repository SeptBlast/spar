package cache

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"
	testingclock "k8s.io/utils/clock/testing"

	"github.com/SeptBlast/spar/internal/cluster"
)

func TestOutageNeedsSustainedUnansweredRequests(t *testing.T) {
	clk := testingclock.NewFakeClock(time.Unix(1000, 0))
	o := &outage{clock: clk}
	netErr := errors.New("dial tcp: connection refused")
	observe := func(after time.Duration, err error) bool {
		clk.Step(after)
		return o.observe(err, false)
	}

	// A burst is not an outage.
	for range 5 {
		assert.False(t, observe(time.Second, netErr))
	}
	assert.True(t, observe(6*time.Second, netErr))
	// Counting restarts after a report.
	assert.False(t, observe(time.Second, netErr))
	// Any answer from the server ends the streak.
	assert.False(t, observe(time.Second, apierrors.NewServiceUnavailable("later")))
	assert.False(t, observe(time.Second, netErr))
	assert.False(t, observe(time.Second, netErr))
	assert.False(t, observe(time.Second, nil))
	// Slow failures (dial timeouts) need only two.
	assert.False(t, observe(time.Second, netErr))
	assert.True(t, observe(outageSlow, netErr))
}

func TestInformerNetworkFailuresReportUnreachableAndStayCached(t *testing.T) {
	f := newFixture(t)
	reported := make(chan *cluster.Conn, 1)
	f.mgr.onDown = func(_ string, conn *cluster.Conn, _ error) {
		select {
		case reported <- conn:
		default:
		}
	}
	f.dyn.PrependReactor("list", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		f.clk.Step(outageSlow)
		return true, nil, errors.New("dial tcp: connection refused")
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = f.mgr.Acquire(ctx, cmKey())
	}()
	select {
	case conn := <-reported:
		assert.Same(t, f.conns["c1"], conn)
	case <-time.After(10 * time.Second):
		t.Fatal("outage not reported")
	}
	cancel()
	<-done
}

// An unreachable cluster keeps its informers: a later Acquire must not stop
// the one existing subscriptions read.
func TestAcquireKeepsInformersOfRetainedConn(t *testing.T) {
	f := newFixture(t)
	mgr := cluster.NewManager(nil, []string{writeConfig(t)}, nil, cluster.ManagerOptions{
		Connector: func(cluster.Context) (*cluster.Conn, error) {
			return &cluster.Conn{Dynamic: f.dyn, Metadata: f.meta}, nil
		},
		Clock: f.clk,
	})
	t.Cleanup(mgr.Close)
	m := NewManager(mgr.Get, Options{Clock: f.clk})
	t.Cleanup(m.Shutdown)
	conn, err := mgr.Connect(t.Context(), "c1")
	require.NoError(t, err)
	key := cmKey()
	h, err := m.Acquire(syncCtx(t), key)
	require.NoError(t, err)

	mgr.MarkUnreachable("c1", conn, "down")
	_, err = m.Acquire(syncCtx(t), key)
	require.Error(t, err)
	require.Equal(t, 1, m.ActiveCount())
	require.Len(t, h.Store().List(), 1)
}

func TestPeekListNeverStartsAnInformer(t *testing.T) {
	f := newFixture(t)
	_, ok := f.mgr.PeekList(cmKey())
	require.False(t, ok)
	require.Zero(t, f.mgr.ActiveCount())
	_, err := f.mgr.Acquire(syncCtx(t), cmKey())
	require.NoError(t, err)
	items, ok := f.mgr.PeekList(cmKey())
	require.True(t, ok)
	require.Len(t, items, 1)
}

func writeConfig(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "kubeconfig")
	require.NoError(t, os.WriteFile(p, []byte(`apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: "https://127.0.0.1:1"}}]
users: [{name: u, user: {token: x}}]
contexts: [{name: c1, context: {cluster: c, user: u}}]
`), 0o600))
	return p
}
