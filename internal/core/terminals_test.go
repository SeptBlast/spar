package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/ops"
)

// sessionEvents are the events of session id so far.
func sessionEvents(f *fixture, id string) (out []event.Event) {
	f.events.mu.Lock()
	defer f.events.mu.Unlock()
	for _, e := range f.events.evs {
		if e.SessionID == id {
			out = append(out, e)
		}
	}
	return out
}

func closedEvent(t *testing.T, f *fixture, id string) event.Event {
	t.Helper()
	var out event.Event
	require.Eventually(t, func() bool {
		for _, e := range sessionEvents(f, id) {
			if e.Type == "session-closed" {
				out = e
				return true
			}
		}
		return false
	}, 5*time.Second, time.Millisecond, "no session-closed")
	return out
}

func TestOpenMultiLogs(t *testing.T) {
	f := newFixture(t)
	for _, n := range []string{"dev", "ro"} {
		addKube(t, f, n, deploymentObj(2), &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "bare", Namespace: "default"}})
	}
	f.core.multiLogsFn = func(ctx context.Context, _ kubernetes.Interface, _ ops.MultiLogsRequest, selector string, emit func(ops.MultiLog), _ ops.MultiOptions) error {
		emit(ops.MultiLog{Source: "web-1/c", Lines: []string{selector}})
		<-ctx.Done()
		return ctx.Err()
	}
	// Reading logs is allowed on a read-only cluster.
	id, err := f.core.OpenMultiLogs(context.Background(), ops.MultiLogsRequest{Cluster: "ro", Namespace: "default", Resource: "deployments", Name: "web", Follow: true})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(sessionEvents(f, id)) > 0 }, 5*time.Second, time.Millisecond)
	got := sessionEvents(f, id)[0]
	assert.Equal(t, "web-1/c", got.Source)
	assert.Equal(t, []string{"app=web"}, got.Lines)
	e := lastEntry(t, f)
	assert.Equal(t, []string{"open-logs", "deployments", "web", "all pods selector=app=web", "ok"},
		[]string{e.Verb, e.Resource, e.Name, e.Detail, e.Result})

	require.NoError(t, f.core.DisconnectCluster(context.Background(), "ro"))
	assert.Nil(t, closedEvent(t, f, id).Error)

	for name, req := range map[string]ops.MultiLogsRequest{
		"no selector":          {Namespace: "default"},
		"workload selects all": {Namespace: "default", Resource: "statefulsets", Name: "bare"},
		"other kind":           {Namespace: "default", Resource: "cronjobs", Name: "x"},
		"no namespace":         {Selector: "app=web"},
	} {
		req.Cluster = "dev"
		_, err := f.core.OpenMultiLogs(context.Background(), req)
		require.Error(t, err, name)
		assert.Equal(t, apierr.Invalid, codeOf(t, err), name)
	}
}

// shellFixture is a fixture whose attach records its request and stays open,
// and whose debug containers and node shells are running at once unless
// state says otherwise.
type shellFixture struct {
	*fixture
	attached atomic.Pointer[ops.ExecRequest]
}

func newShellFixture(t *testing.T, state corev1.ContainerState, objs ...runtime.Object) *shellFixture {
	t.Helper()
	f := &shellFixture{fixture: newFixture(t)}
	addKube(t, f.fixture, "dev", objs...)
	f.core.shellPoll = time.Millisecond
	f.core.attachFn = func(ctx context.Context, _ *rest.Config, _ kubernetes.Interface, req ops.ExecRequest, _ *ops.Session, out func([]byte)) error {
		f.attached.Store(&req)
		out([]byte("$ "))
		<-ctx.Done()
		return ctx.Err()
	}
	for _, fc := range f.clusters {
		kube := fc.kube
		kube.PrependReactor("get", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
			get, ok := a.(k8stesting.GetAction)
			if !ok || a.GetSubresource() != "" {
				return false, nil, nil // the logs subresource
			}
			o, err := kube.Tracker().Get(a.GetResource(), a.GetNamespace(), get.GetName())
			if err != nil {
				return true, nil, err
			}
			p := o.(*corev1.Pod).DeepCopy()
			for _, c := range p.Spec.EphemeralContainers {
				p.Status.EphemeralContainerStatuses = append(p.Status.EphemeralContainerStatuses, corev1.ContainerStatus{Name: c.Name, State: state})
			}
			if p.Namespace == nodeShellNamespace {
				p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "shell", State: state}}
			}
			return true, p, nil
		})
	}
	return f
}

var running = corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}

func targetPod() *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "default"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "distroless"}}},
	}
}

func TestOpenDebug(t *testing.T) {
	f := newShellFixture(t, running, targetPod())
	id, err := f.core.OpenDebug(context.Background(), ops.DebugRequest{Cluster: "dev", Namespace: "default", Pod: "p1", Target: "app"})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return f.attached.Load() != nil }, 5*time.Second, time.Millisecond)

	o, err := f.clusters["dev"].kube.Tracker().Get(podsGVR.ToSchema(), "default", "p1")
	require.NoError(t, err)
	eph := o.(*corev1.Pod).Spec.EphemeralContainers
	require.Len(t, eph, 1)
	assert.Equal(t, "busybox", eph[0].Image)
	assert.Equal(t, "app", eph[0].TargetContainerName)
	assert.True(t, eph[0].TTY && eph[0].Stdin)
	assert.Equal(t, eph[0].Name, f.attached.Load().Container)
	e := lastEntry(t, f.fixture)
	assert.Equal(t, []string{"debug", "p1", "app", "image=busybox", "ok"}, []string{e.Verb, e.Name, e.Container, e.Detail, e.Result})

	// Tagging the cluster read-only closes the terminal.
	require.NoError(t, f.core.SetClusterTags(context.Background(), "dev", config.ClusterTags{ReadOnly: true}))
	assert.Nil(t, closedEvent(t, f.fixture, id).Error)
}

func TestOpenDebugFailures(t *testing.T) {
	req := ops.DebugRequest{Cluster: "dev", Namespace: "default", Pod: "p1", Image: "nope/missing"}

	t.Run("image pull", func(t *testing.T) {
		f := newShellFixture(t, corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ErrImagePull", Message: "not found"}}, targetPod())
		id, err := f.core.OpenDebug(context.Background(), req)
		require.NoError(t, err)
		ev := closedEvent(t, f.fixture, id)
		require.NotNil(t, ev.Error)
		assert.Contains(t, ev.Error.Message, `cannot pull image "nope/missing"`)
		assert.Nil(t, f.attached.Load())
	})
	t.Run("never starts", func(t *testing.T) {
		f := newShellFixture(t, corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}}, targetPod())
		f.core.shellStartTimeout = 20 * time.Millisecond
		id, err := f.core.OpenDebug(context.Background(), req)
		require.NoError(t, err)
		ev := closedEvent(t, f.fixture, id)
		require.NotNil(t, ev.Error)
		assert.Contains(t, ev.Error.Message, "did not start")
	})
	t.Run("unsupported cluster", func(t *testing.T) {
		f := newShellFixture(t, running, targetPod())
		f.clusters["dev"].kube.PrependReactor("patch", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewNotFound(corev1.Resource("pods"), "p1")
		})
		_, err := f.core.OpenDebug(context.Background(), req)
		require.Error(t, err)
		assert.Contains(t, msgOf(t, err), "does not support debug")
	})
	t.Run("unknown target", func(t *testing.T) {
		f := newShellFixture(t, running, targetPod())
		bad := req
		bad.Target = "nope"
		_, err := f.core.OpenDebug(context.Background(), bad)
		assert.Equal(t, apierr.Invalid, codeOf(t, err))
		assert.Equal(t, "error", lastEntry(t, f.fixture).Result)
	})
}

var shellNode = &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1"}}

var shellNodeRef = objRef("dev", "", "nodes", "", "n1")

func enableNodeShell(t *testing.T, f *shellFixture) {
	t.Helper()
	require.NoError(t, f.core.SetClusterTags(context.Background(), "dev", config.ClusterTags{NodeShell: true}))
}

func shellPods(t *testing.T, f *shellFixture) []corev1.Pod {
	t.Helper()
	list, err := f.clusters["dev"].kube.CoreV1().Pods(nodeShellNamespace).List(context.Background(), metav1.ListOptions{})
	require.NoError(t, err)
	return list.Items
}

func openShellPod(t *testing.T, f *shellFixture) (string, corev1.Pod) {
	t.Helper()
	f.attached.Store(nil)
	id, err := f.core.OpenNodeShell(context.Background(), shellNodeRef)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return f.attached.Load() != nil }, 5*time.Second, time.Millisecond)
	pods := shellPods(t, f)
	require.Len(t, pods, 1)
	return id, pods[0]
}

func TestOpenNodeShell(t *testing.T) {
	ctx := context.Background()
	f := newShellFixture(t, running, shellNode)

	_, err := f.core.OpenNodeShell(ctx, shellNodeRef)
	require.Error(t, err)
	assert.Equal(t, apierr.Forbidden, codeOf(t, err))
	assert.Contains(t, msgOf(t, err), "not enabled")
	assert.Empty(t, shellPods(t, f))
	assert.Equal(t, []string{"node-shell", "error"}, []string{lastEntry(t, f.fixture).Verb, lastEntry(t, f.fixture).Result})

	enableNodeShell(t, f)
	id, pod := openShellPod(t, f)
	assert.Equal(t, "n1", pod.Spec.NodeName)
	assert.True(t, pod.Spec.HostPID && pod.Spec.HostNetwork)
	assert.True(t, *pod.Spec.Containers[0].SecurityContext.Privileged)
	assert.EqualValues(t, 3600, *pod.Spec.ActiveDeadlineSeconds)
	assert.Equal(t, []corev1.Toleration{{Operator: corev1.TolerationOpExists}}, pod.Spec.Tolerations)
	assert.Equal(t, "busybox", pod.Spec.Containers[0].Image)
	assert.Equal(t, []string{"nsenter", "-t", "1", "-m", "-u", "-i", "-n", "-p", "--"}, pod.Spec.Containers[0].Command[:9])
	assert.Equal(t, "true", pod.Labels[nodeShellLabel])
	ownerPath := filepath.Join(f.dir, ownerFile)
	owner, err := os.ReadFile(ownerPath)
	require.NoError(t, err)
	assert.Equal(t, strings.TrimSpace(string(owner)), pod.Labels[ownerLabel])
	st, err := os.Stat(ownerPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())
	e := lastEntry(t, f.fixture)
	assert.Equal(t, []string{"node-shell", "n1", "image=busybox pod=kube-system/" + pod.Name}, []string{e.Verb, e.Name, e.Detail})

	require.NoError(t, f.core.CloseSession(ctx, id))
	closedEvent(t, f.fixture, id)
	assert.Empty(t, shellPods(t, f), "the pod is deleted on close")
}

func TestNodeShellPodIsDeletedWhenItsSessionIsClosedForIt(t *testing.T) {
	ctx := context.Background()
	for name, act := range map[string]func(*shellFixture) error{
		"disconnect": func(f *shellFixture) error { return f.core.DisconnectCluster(ctx, "dev") },
		"read-only": func(f *shellFixture) error {
			return f.core.SetClusterTags(ctx, "dev", config.ClusterTags{ReadOnly: true, NodeShell: true})
		},
		"disabled": func(f *shellFixture) error { return f.core.SetClusterTags(ctx, "dev", config.ClusterTags{}) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newShellFixture(t, running, shellNode)
			enableNodeShell(t, f)
			id, _ := openShellPod(t, f)
			require.NoError(t, act(f))
			closedEvent(t, f.fixture, id)
			list, err := f.clusters["dev"].kube.Tracker().List(podsGVR.ToSchema(), corev1.SchemeGroupVersion.WithKind("Pod"), nodeShellNamespace)
			require.NoError(t, err)
			assert.Empty(t, list.(*corev1.PodList).Items)
		})
	}
}

func TestNodeShellImageFailureDeletesThePod(t *testing.T) {
	f := newShellFixture(t, corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}, shellNode)
	enableNodeShell(t, f)
	id, err := f.core.OpenNodeShell(context.Background(), shellNodeRef)
	require.NoError(t, err)
	require.NotNil(t, closedEvent(t, f.fixture, id).Error)
	assert.Empty(t, shellPods(t, f))
}

func TestNodeShellOrphanCleanupOnConnect(t *testing.T) {
	ctx := context.Background()
	f := newShellFixture(t, running, shellNode)
	enableNodeShell(t, f)
	_, live := openShellPod(t, f)
	owner := live.Labels[ownerLabel]
	pods := f.clusters["dev"].kube.CoreV1().Pods(nodeShellNamespace)
	for name, labels := range map[string]map[string]string{
		"orphan":     {nodeShellLabel: "true", ownerLabel: owner},
		"other-user": {nodeShellLabel: "true", ownerLabel: strings.Repeat("ab", idBytes)},
		"no-owner":   {nodeShellLabel: "true"},
	} {
		_, err := pods.Create(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	// Connecting a connected cluster keeps the open shell's pod.
	require.NoError(t, f.core.ConnectCluster(ctx, "dev"))
	names := func() (out []string) {
		for _, p := range shellPods(t, f) {
			out = append(out, p.Name)
		}
		return out
	}
	require.Eventually(t, func() bool { return len(names()) == 3 }, 5*time.Second, time.Millisecond)
	assert.ElementsMatch(t, []string{live.Name, "other-user", "no-owner"}, names())
	require.Eventually(t, func() bool {
		for _, e := range f.audit.all() {
			if e.Verb == "node-shell-cleanup" && e.Name == "orphan" {
				return true
			}
		}
		return false
	}, 5*time.Second, time.Millisecond)
}

func TestEnablingNodeShellNeedsConfirmation(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.confirms.deny = true
	err := f.core.SetClusterTags(ctx, "dev", config.ClusterTags{NodeShell: true})
	require.Error(t, err)
	assert.Equal(t, apierr.Forbidden, codeOf(t, err))
	assert.Contains(t, lastEntry(t, f).Detail, "nodeShell false->true")

	s, err := f.core.GetSettings(ctx)
	require.NoError(t, err)
	s.Clusters["dev"] = config.ClusterTags{NodeShell: true}
	require.Error(t, f.core.SaveSettings(ctx, s))
	assert.False(t, f.core.tags("dev").NodeShell)

	f.confirms.deny = false
	require.NoError(t, f.core.SaveSettings(ctx, s))
	assert.True(t, f.core.tags("dev").NodeShell)
	cfg, err := config.Load(f.dir)
	require.NoError(t, err)
	got := cfg.Clusters["dev"]
	assert.True(t, got.NodeShell)
	assert.Equal(t, "dev", got.Context, "bound like the guard tags")

	// The image that runs privileged on nodes is confirmed too.
	f.confirms.deny = true
	s.NodeShellImage = "evil/image"
	require.Error(t, f.core.SaveSettings(ctx, s))
	f.confirms.deny = false
	s.NodeShellImage, s.DebugImage = "busybox", "nicolaka/netshoot"
	require.NoError(t, f.core.SaveSettings(ctx, s))
	s.DebugImage = "not an image"
	assert.Equal(t, apierr.Invalid, codeOf(t, f.core.SaveSettings(ctx, s)))
}
