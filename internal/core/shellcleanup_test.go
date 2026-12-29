package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/ops"
)

// shellPodNames reads the tracker: it works while disconnected too.
func shellPodNames(t *testing.T, f *shellFixture) (out []string) {
	t.Helper()
	list, err := f.clusters["dev"].kube.Tracker().List(podsGVR.ToSchema(), corev1.SchemeGroupVersion.WithKind("Pod"), nodeShellNamespace)
	require.NoError(t, err)
	for _, p := range list.(*corev1.PodList).Items {
		out = append(out, p.Name)
	}
	return out
}

func gone(t *testing.T, f *shellFixture) {
	t.Helper()
	require.Eventually(t, func() bool { return len(shellPodNames(t, f)) == 0 }, 5*time.Second, time.Millisecond, "the pod is left")
}

// failDeletes makes the next n pod deletes fail; n < 0 fails them all until
// the returned value is stored as 0.
func failDeletes(f *shellFixture, n int) *atomic.Int64 {
	left := &atomic.Int64{}
	left.Store(int64(n))
	f.clusters["dev"].kube.PrependReactor("delete", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		if left.Load() == 0 {
			return false, nil, nil
		}
		left.Add(-1)
		return true, nil, errors.New("boom")
	})
	return left
}

// Two processes over one SPAR_HOME: the second must not take the first's live
// node shell for an orphan, and does once the first is gone.
func TestNodeShellOfAnotherRunningProcessIsKept(t *testing.T) {
	ctx := context.Background()
	a := newShellFixture(t, running, shellNode)
	enableNodeShell(t, a)
	_, pod := openShellPod(t, a)

	// A second process: its own Core and connections over the same files and
	// API server.
	b := &shellFixture{fixture: newFixtureWith(t, false)}
	b.core.dir = a.core.dir
	b.clusters["dev"].kube, b.clusters["dev"].conn.Kube = a.clusters["dev"].kube, a.clusters["dev"].kube
	require.NoError(t, b.core.ConnectCluster(ctx, "dev"))
	require.Never(t, func() bool { return len(shellPodNames(t, a)) == 0 }, 200*time.Millisecond, 5*time.Millisecond)
	assert.Equal(t, []string{pod.Name}, shellPodNames(t, a))

	// The first process dies: its lock is released, its pod is left behind.
	a.core.instanceMu.Lock()
	lock := a.core.lockPath(a.core.instance)
	require.NoError(t, a.core.instanceLock.Close())
	a.core.instanceMu.Unlock()
	require.NoError(t, b.core.ConnectCluster(ctx, "dev"))
	gone(t, a)
	require.Eventually(t, func() bool {
		_, err := os.Stat(lock)
		return errors.Is(err, os.ErrNotExist)
	}, 5*time.Second, time.Millisecond, "the stale lock file stays")
}

func TestNodeShellDeleteIsRetried(t *testing.T) {
	f := newShellFixture(t, running, shellNode)
	f.core.shellRetry = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	enableNodeShell(t, f)
	id, _ := openShellPod(t, f)
	failDeletes(f, 2)
	require.NoError(t, f.core.CloseSession(context.Background(), id))
	gone(t, f)
}

func leftover(f *shellFixture) (event.Event, bool) {
	return f.events.find(func(e event.Event) bool { return e.Type == leftoverEvent })
}

// A delete that keeps failing is reported, and tried again when the cluster
// is Ready again, without a new node shell.
func TestNodeShellPendingDeleteRunsOnReconnect(t *testing.T) {
	ctx := context.Background()
	f := newShellFixture(t, running, shellNode)
	f.core.shellRetry = []time.Duration{time.Millisecond}
	enableNodeShell(t, f)
	id, pod := openShellPod(t, f)
	failing := failDeletes(f, -1)
	require.NoError(t, f.core.CloseSession(ctx, id))
	require.Eventually(t, func() bool { _, ok := leftover(f); return ok }, 5*time.Second, time.Millisecond)
	ev, _ := leftover(f)
	assert.Contains(t, ev.Error.Message, pod.Name)
	e := lastEntry(t, f.fixture)
	assert.Equal(t, []string{"node-shell-delete", pod.Name, "error"}, []string{e.Verb, e.Name, e.Result})

	failing.Store(0)
	// The manager's own reconnect runs the same hook as ConnectCluster; here
	// without the orphan cleanup, which the missing owner id turns off.
	require.NoError(t, os.Remove(filepath.Join(f.core.dir, ownerFile)))
	require.NoError(t, f.core.DisconnectCluster(ctx, "dev"))
	_, err := f.core.clusters.Connect(ctx, "dev")
	require.NoError(t, err)
	gone(t, f)
}

// An exec plugin's cluster that went unreachable is not contacted again: the
// delete would run the plugin.
func TestNodeShellDeleteWaitsForExecAuthClusters(t *testing.T) {
	f := newShellFixture(t, running, shellNode)
	enableNodeShell(t, f)
	conn, ok := f.core.clusters.Get("dev")
	require.True(t, ok)
	conn.ExecAuth = true // the manager's dial copies the context's, false here
	openShellPod(t, f)
	f.core.clusters.MarkUnreachable("dev", conn, "network down")
	// The fake context is not an exec one, so the manager kept the session.
	f.core.sessions.CloseCluster("dev")
	require.Eventually(t, func() bool { _, ok := leftover(f); return ok }, 5*time.Second, time.Millisecond)
	assert.Len(t, shellPodNames(t, f), 1)
}

func TestDisconnectStopsOrphanCleanup(t *testing.T) {
	ctx := context.Background()
	f := newShellFixture(t, running, shellNode)
	enableNodeShell(t, f)
	id, pod := openShellPod(t, f)
	require.NoError(t, f.core.CloseSession(ctx, id))
	gone(t, f)
	orphan := pod.DeepCopy()
	orphan.Labels[instanceLabel] = ""
	orphan.ResourceVersion = ""
	require.NoError(t, f.clusters["dev"].kube.Tracker().Create(podsGVR.ToSchema(), orphan, nodeShellNamespace))

	listing, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f.clusters["dev"].kube.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		once.Do(func() { close(listing); <-release })
		return false, nil, nil
	})
	require.NoError(t, f.core.ConnectCluster(ctx, "dev"))
	<-listing
	done := make(chan error)
	go func() { done <- f.core.DisconnectCluster(ctx, "dev") }()
	require.NoError(t, <-done)
	close(release)
	require.Never(t, func() bool { return len(shellPodNames(t, f)) == 0 }, 200*time.Millisecond, 5*time.Millisecond)
}

// A new page of the UI closes what the old one left open.
func TestFrontendReadyClosesThePreviousPagesSessions(t *testing.T) {
	ctx := context.Background()
	f := newShellFixture(t, running, shellNode)
	addKube(t, f.fixture, "dev", targetPod())
	block := func(ctx context.Context, _ *rest.Config, _ kubernetes.Interface, _ ops.ExecRequest, _ *ops.Session, _ func([]byte)) error {
		<-ctx.Done()
		return ctx.Err()
	}
	f.core.execFn = block
	f.core.logsFn = func(ctx context.Context, _ kubernetes.Interface, _ ops.LogsRequest, _ func([]string), _ ops.LogOptions) error {
		<-ctx.Done()
		return ctx.Err()
	}
	enableNodeShell(t, f)
	shell, _ := openShellPod(t, f)
	logs, err := f.core.OpenLogs(ctx, ops.LogsRequest{Cluster: "dev", Namespace: "default", Pod: "p1"})
	require.NoError(t, err)
	exec, err := f.core.OpenExec(ctx, ops.ExecRequest{Cluster: "dev", Namespace: "default", Pod: "p1"})
	require.NoError(t, err)
	debug, err := f.core.OpenDebug(ctx, ops.DebugRequest{Cluster: "dev", Namespace: "default", Pod: "p1"})
	require.NoError(t, err)

	require.NoError(t, f.core.FrontendReady(ctx))
	for _, id := range []string{shell, logs, exec, debug} {
		closedEvent(t, f.fixture, id)
	}
	gone(t, f)
}

func TestOpenNodeShellDuringShutdownMakesNoPod(t *testing.T) {
	f := newShellFixture(t, running, shellNode)
	enableNodeShell(t, f)
	f.core.sessions.CloseAll()
	_, err := f.core.OpenNodeShell(context.Background(), shellNodeRef)
	require.Error(t, err)
	assert.Empty(t, shellPodNames(t, f))
}

func TestNodeShellImageDialogShowsTheNewImageWhole(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	s, err := f.core.GetSettings(ctx)
	require.NoError(t, err)
	s.NodeShellImage = "registry.example/" + strings.Repeat("o", 480)
	require.NoError(t, f.core.SaveSettings(ctx, s))
	s.NodeShellImage = "registry.example/" + strings.Repeat("n", 480) + ":the-end"
	f.confirms.deny = true
	require.Error(t, f.core.SaveSettings(ctx, s))
	asked := f.confirms.messages()
	assert.Contains(t, asked[len(asked)-1], s.NodeShellImage)
}

// kubectl debug shows the output of a command that ends before it can attach.
func TestDebugCommandThatExitsShowsItsLogs(t *testing.T) {
	f := newShellFixture(t, corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Completed"}}, targetPod())
	id, err := f.core.OpenDebug(context.Background(), ops.DebugRequest{Cluster: "dev", Namespace: "default", Pod: "p1", Command: []string{"ps"}})
	require.NoError(t, err)
	assert.Nil(t, closedEvent(t, f.fixture, id).Error)
	var out strings.Builder
	for _, e := range sessionEvents(f.fixture, id) {
		out.WriteString(e.Data)
	}
	assert.Contains(t, out.String(), "fake logs")
	assert.Contains(t, out.String(), "exit code 0")
}

// A container that never started has no log: its message is what says why.
func TestDebugContainerThatNeverStartedShowsItsMessage(t *testing.T) {
	f := newShellFixture(t, corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
		Reason: "StartError", ExitCode: 128, Message: `exec: "nope": executable file not found`,
	}}, targetPod())
	id, err := f.core.OpenDebug(context.Background(), ops.DebugRequest{Cluster: "dev", Namespace: "default", Pod: "p1", Command: []string{"nope"}})
	require.NoError(t, err)
	closedEvent(t, f.fixture, id)
	var out strings.Builder
	for _, e := range sessionEvents(f.fixture, id) {
		out.WriteString(e.Data)
	}
	assert.Contains(t, out.String(), "executable file not found")
}

// Concurrent cleanups must not take each other's probe for a running process.
func TestConcurrentProbesOfAStaleInstance(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, os.MkdirAll(filepath.Join(f.core.dir, instanceDir), 0o700))
	id := strings.Repeat("ab", idBytes)
	for range 200 {
		require.NoError(t, os.WriteFile(f.core.lockPath(id), nil, 0o600))
		var alive atomic.Int64
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range 8 {
			wg.Go(func() {
				<-start
				if !f.core.instanceGone(id) {
					alive.Add(1)
				}
			})
		}
		close(start)
		wg.Wait()
		require.Zero(t, alive.Load(), "a dead process was taken to run")
	}
}
