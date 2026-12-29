package core

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/streaming/pkg/httpstream"
	testingclock "k8s.io/utils/clock/testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/forward"
)

// idleConn is an upstream connection that only ever closes.
type idleConn struct {
	httpstream.Connection
	once   sync.Once
	closed chan bool
}

func (c *idleConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *idleConn) CloseChan() <-chan bool { return c.closed }

// forwardFixture is newFixture with a running pod "web" in every cluster and
// a dialer that reaches nothing.
func forwardFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	for _, n := range []string{"dev", "prod", "ro"} {
		addKube(t, f, n, &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		})
	}
	f.core.forwardDialFn = func(context.Context, *rest.Config, kubernetes.Interface, string, string) (httpstream.Connection, error) {
		return &idleConn{closed: make(chan bool)}, nil
	}
	return f
}

func forwardReq(cluster string) forward.Request {
	return forward.Request{Cluster: cluster, Namespace: "default", Kind: forward.KindPod, Name: "web", Port: "80"}
}

func startForwardOK(t *testing.T, f *fixture, cluster string) forward.Forward {
	t.Helper()
	fw, err := f.core.StartPortForward(context.Background(), forwardReq(cluster))
	require.NoError(t, err)
	return fw
}

func (f *fixture) waitForward(t *testing.T, id string, state forward.State) forward.Forward {
	t.Helper()
	var got forward.Forward
	require.Eventually(t, func() bool {
		_, ok := f.events.find(func(ev event.Event) bool {
			fw, isForward := ev.Forward.(forward.Forward)
			if ev.Type != "port-forward" || !isForward || fw.ID != id || fw.State != state {
				return false
			}
			got = fw
			return true
		})
		return ok
	}, 5*time.Second, 5*time.Millisecond)
	return got
}

func assertClosed(t *testing.T, addr string) {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err == nil {
		_ = c.Close()
	}
	assert.Error(t, err, "still listening on %s", addr)
}

func TestPortForwardStartStopAudited(t *testing.T) {
	f := forwardFixture(t)
	fw := startForwardOK(t, f, "dev")
	f.waitForward(t, fw.ID, forward.Active)
	list, err := f.core.ListPortForwards(context.Background())
	require.NoError(t, err)
	require.Len(t, list, 1)

	require.NoError(t, f.core.StopPortForward(context.Background(), fw.ID))
	f.waitForward(t, fw.ID, forward.Stopped)
	assertClosed(t, fw.Address)

	entries := f.audit.all()
	require.Len(t, entries, 2)
	for i, verb := range []string{"port-forward-start", "port-forward-stop"} {
		e := entries[i]
		assert.Equal(t, verb, e.Verb)
		assert.Equal(t, "dev", e.Cluster)
		assert.Equal(t, "pods", e.Resource)
		assert.Equal(t, "web", e.Name)
		assert.Equal(t, "ok", e.Result)
		assert.Contains(t, e.Detail, "port=80")
		assert.Contains(t, e.Detail, fw.Address)
	}
}

func TestPortForwardRefusedOnReadOnlyCluster(t *testing.T) {
	f := forwardFixture(t)
	ctx := context.Background()
	_, err := f.core.StartPortForward(ctx, forwardReq("ro"))
	require.Error(t, err)
	assert.Equal(t, apierr.Forbidden, codeOf(t, err))
	_, err = f.core.SaveForward(ctx, forwardReq("ro"))
	require.Error(t, err)
	assert.Equal(t, apierr.Forbidden, codeOf(t, err))
	assert.Empty(t, f.clusters["ro"].kube.Actions(), "read-only cluster must not be contacted")
	list, err := f.core.ListPortForwards(ctx)
	require.NoError(t, err)
	assert.Empty(t, list)
	entries := f.audit.all()
	require.Len(t, entries, 2)
	for _, e := range entries {
		assert.Equal(t, "error", e.Result)
		assert.Contains(t, e.Error, "read-only")
	}
}

func TestPortForwardsEndWithTheirCluster(t *testing.T) {
	ctx := context.Background()
	for name, end := range map[string]func(*testing.T, *fixture){
		"disconnect": func(t *testing.T, f *fixture) { require.NoError(t, f.core.DisconnectCluster(ctx, "dev")) },
		"read-only tag": func(t *testing.T, f *fixture) {
			require.NoError(t, f.core.SetClusterTags(ctx, "dev", config.ClusterTags{ReadOnly: true}))
		},
		"credentials expired": func(t *testing.T, f *fixture) {
			conn, ok := f.core.clusters.Get("dev")
			require.True(t, ok)
			f.core.clusters.MarkAuthExpired("dev", conn, "expired")
		},
		"kubeconfig entry reloaded": func(t *testing.T, f *fixture) {
			path := filepath.Join(f.dir, "kubeconfig")
			b, err := os.ReadFile(path)
			require.NoError(t, err)
			next := filepath.Join(f.dir, "other")
			require.NoError(t, os.WriteFile(next, b, 0o600))
			f.core.clusters.SetSources([]string{next})
		},
		"shutdown": func(_ *testing.T, f *fixture) { f.core.Shutdown(5 * time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			f := forwardFixture(t)
			fw := startForwardOK(t, f, "dev")
			kept := startForwardOK(t, f, "prod")
			f.waitForward(t, fw.ID, forward.Active)
			end(t, f)
			f.waitForward(t, fw.ID, forward.Stopped)
			assertClosed(t, fw.Address)
			if name == "disconnect" || name == "read-only tag" || name == "credentials expired" {
				list, err := f.core.ListPortForwards(ctx)
				require.NoError(t, err)
				require.Len(t, list, 1)
				assert.Equal(t, kept.ID, list[0].ID)
			}
			var audited bool
			for _, e := range f.audit.all() {
				audited = audited || e.Verb == "port-forward-stop" && e.Cluster == "dev"
			}
			assert.True(t, audited)
		})
	}
}

func TestPortForwardAuthFailureMarksTheCluster(t *testing.T) {
	f := forwardFixture(t)
	f.core.forwardDialFn = func(context.Context, *rest.Config, kubernetes.Interface, string, string) (httpstream.Connection, error) {
		return nil, apierr.New(apierr.AuthExpired, "token expired")
	}
	fw, err := f.core.StartPortForward(context.Background(), forwardReq("dev"))
	// The dial runs after Start, so the forward may or may not be returned.
	if err == nil {
		f.waitForward(t, fw.ID, forward.Stopped)
	}
	require.Eventually(t, func() bool { return f.state("dev") == cluster.AuthExpired }, 5*time.Second, 5*time.Millisecond)
}

func TestSavedForwardsStartOnlyOnRequestAndStayWithTheirContext(t *testing.T) {
	f := forwardFixture(t)
	ctx := context.Background()
	saved, err := f.core.SaveForward(ctx, forwardReq("dev"))
	require.NoError(t, err)
	kc := filepath.Join(f.dir, "kubeconfig")
	assert.Equal(t, kc, saved.File)
	assert.Equal(t, "dev", saved.Context)

	list, err := f.core.ListPortForwards(ctx)
	require.NoError(t, err)
	assert.Empty(t, list, "saving starts nothing")
	dials := f.dials.Load()
	require.NoError(t, f.core.DisconnectCluster(ctx, "dev"))
	all, err := f.core.ListSavedForwards(ctx)
	require.NoError(t, err)
	require.Len(t, all, 1)
	_, err = f.core.StartSavedForward(ctx, saved.ID)
	require.Error(t, err)
	assert.Equal(t, apierr.Unreachable, codeOf(t, err))
	assert.Equal(t, dials, f.dials.Load(), "a saved forward never connects")

	// Another file, listed first, has the "dev" ID now: the saved forward
	// follows its own file and context.
	other := filepath.Join(f.dir, "first")
	require.NoError(t, os.WriteFile(other, []byte(fmt.Sprintf(`apiVersion: v1
kind: Config
clusters: [{name: x, cluster: {server: "https://x"}}]
users: [{name: u, user: {token: abc}}]
contexts: [{name: %q, context: {cluster: x, user: u}}]
`, "dev")), 0o600))
	f.core.clusters.SetSources([]string{other})
	all, err = f.core.ListSavedForwards(ctx)
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Empty(t, all[0].Cluster, "a namesake in another file must not take it over")
	_, err = f.core.StartSavedForward(ctx, saved.ID)
	require.Error(t, err)
	assert.Equal(t, apierr.NotFound, codeOf(t, err))

	f.core.clusters.SetSources([]string{other, kc})
	all, err = f.core.ListSavedForwards(ctx)
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, "dev@kubeconfig", all[0].Cluster)

	require.NoError(t, f.core.ConnectCluster(ctx, all[0].Cluster))
	fw, err := f.core.StartSavedForward(ctx, saved.ID)
	require.NoError(t, err)
	assert.Equal(t, "dev@kubeconfig", fw.Cluster)
	assert.Equal(t, saved.ID, fw.SavedID)

	require.NoError(t, f.core.DeleteSavedForward(ctx, saved.ID))
	all, err = f.core.ListSavedForwards(ctx)
	require.NoError(t, err)
	assert.Empty(t, all)
}

// quickForwards replaces the forward manager with one that checks often.
func (f *fixture) quickForwards() {
	f.core.forwards = forward.NewManager(func(fw forward.Forward) {
		f.events.emit(event.Event{Type: "port-forward", Forward: fw})
	}, forward.Options{CheckInterval: 5 * time.Millisecond, BackoffMin: time.Millisecond, BackoffMax: 5 * time.Millisecond})
}

// execCluster adds a connected cluster "sso" whose user runs a credential
// plugin, with the pod "web".
func execCluster(t *testing.T, f *fixture) {
	t.Helper()
	path := filepath.Join(f.dir, "sso-config")
	require.NoError(t, os.WriteFile(path, []byte(`apiVersion: v1
kind: Config
clusters: [{name: sso, cluster: {server: "https://sso"}}]
users: [{name: sso, user: {exec: {apiVersion: client.authentication.k8s.io/v1, command: login, interactiveMode: Never}}}]
contexts: [{name: sso, context: {cluster: sso, user: sso}}]
`), 0o600))
	fc := newFakeCluster(t, "sso")
	fc.conn.ExecAuth = true
	f.clusters["sso"] = fc
	addKube(t, f, "sso", &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	})
	f.core.clusters.SetSources([]string{filepath.Join(f.dir, "kubeconfig"), path})
	require.NoError(t, f.core.ConnectCluster(context.Background(), "sso"))
}

var errNoRoute = &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("no route to host")}

// failingPods makes reading pods on "sso" fail while down, each failure
// taking step of the outage clock.
func failingPods(t *testing.T, f *fixture, step time.Duration) (down *atomic.Bool, calls *atomic.Int32) {
	t.Helper()
	clk := testingclock.NewFakePassiveClock(time.Unix(1000, 0))
	f.core.forwardClock = clk
	execCluster(t, f)
	down, calls = &atomic.Bool{}, &atomic.Int32{}
	f.clusters["sso"].kube.PrependReactor("get", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		if !down.Load() {
			return false, nil, nil
		}
		calls.Add(1)
		clk.SetTime(clk.Now().Add(step))
		return true, nil, errNoRoute
	})
	return down, calls
}

func TestExecAuthClusterIsNotRetriedThroughAnOutage(t *testing.T) {
	f := forwardFixture(t)
	f.quickForwards()
	down, calls := failingPods(t, f, 5*time.Second)
	fw := startForwardOK(t, f, "sso")
	f.waitForward(t, fw.ID, forward.Active)
	down.Store(true)
	f.waitForward(t, fw.ID, forward.Stopped)
	assert.Equal(t, cluster.Unreachable, f.state("sso"))
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, int32(3), calls.Load(), "three failures over ten seconds")
}

func TestExecAuthClusterSurvivesAShortBlip(t *testing.T) {
	f := forwardFixture(t)
	f.quickForwards()
	// Eight failures, half a second apart: a four second blip.
	down, calls := failingPods(t, f, 500*time.Millisecond)
	fw := startForwardOK(t, f, "sso")
	f.waitForward(t, fw.ID, forward.Active)
	down.Store(true)
	require.Eventually(t, func() bool { return calls.Load() >= 8 }, 5*time.Second, time.Millisecond)
	down.Store(false)
	assert.Equal(t, cluster.Ready, f.state("sso"))
	list, err := f.core.ListPortForwards(context.Background())
	require.NoError(t, err)
	require.Len(t, list, 1)
}

func TestExecAuthForwardGivesUpDialling(t *testing.T) {
	f := forwardFixture(t)
	f.quickForwards()
	clk := testingclock.NewFakePassiveClock(time.Unix(1000, 0))
	f.core.forwardClock = clk
	execCluster(t, f)
	var dials atomic.Int32
	f.core.forwardDialFn = func(context.Context, *rest.Config, kubernetes.Interface, string, string) (httpstream.Connection, error) {
		dials.Add(1)
		clk.SetTime(clk.Now().Add(5 * time.Second))
		return nil, errNoRoute
	}
	fw := startForwardOK(t, f, "sso")
	f.waitForward(t, fw.ID, forward.Failed)
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, int32(3), dials.Load())
	assert.Equal(t, cluster.Ready, f.state("sso"))
}

func TestShutdownDoesNotWaitForAStuckPlugin(t *testing.T) {
	f := forwardFixture(t)
	f.quickForwards()
	release := make(chan struct{})
	entered := make(chan struct{})
	var stuck atomic.Bool
	var once sync.Once
	f.clusters["dev"].kube.PrependReactor("get", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		if stuck.Load() {
			once.Do(func() { close(entered) })
			<-release
		}
		return false, nil, nil
	})
	t.Cleanup(func() { close(release) })
	fw := startForwardOK(t, f, "dev")
	f.waitForward(t, fw.ID, forward.Active)
	stuck.Store(true)
	<-entered

	done := make(chan struct{})
	go func() {
		f.core.Shutdown(200 * time.Millisecond)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Shutdown waited for the stuck call")
	}
	assertClosed(t, fw.Address)
	entries := f.audit.all()
	assert.Equal(t, "port-forward-stop", entries[len(entries)-1].Verb)
}

func TestRenameContextKeepsSavedForwards(t *testing.T) {
	f := forwardFixture(t)
	ctx := context.Background()
	saved, err := f.core.SaveForward(ctx, forwardReq("dev"))
	require.NoError(t, err)
	require.NoError(t, f.core.RenameContext(ctx, filepath.Join(f.dir, "kubeconfig"), "dev", "staging"))
	all, err := f.core.ListSavedForwards(ctx)
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, saved.ID, all[0].ID)
	assert.Equal(t, "staging", all[0].Context)
	assert.Equal(t, "staging", all[0].Cluster)
}

func TestCapRefusalsAreAudited(t *testing.T) {
	for _, msg := range []string{forward.TooManyForwards, forward.TooManySaved} {
		assert.Equal(t, "invalid: "+msg, auditError(apierr.New(apierr.Invalid, "%s", msg)))
	}
}

// Disconnect hooks run outside the cluster manager's lock, so one for an old
// connection can arrive after a reconnect.
func TestLateDisconnectHookKeepsNewForwards(t *testing.T) {
	ctx := context.Background()
	f := forwardFixture(t)
	old, ok := f.core.clusters.Get("dev")
	require.True(t, ok)
	require.NoError(t, f.core.DisconnectCluster(ctx, "dev"))
	require.NoError(t, f.core.ConnectCluster(ctx, "dev"))
	fw := startForwardOK(t, f, "dev")

	f.core.dropCluster("dev", old)

	list, err := f.core.ListPortForwards(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, fw.ID, list[0].ID)
}
