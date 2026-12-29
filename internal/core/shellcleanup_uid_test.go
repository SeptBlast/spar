package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"
)

// createShells makes the API server store node shell pods with uid and then
// answer with fail (nil answers normally). edit changes what is stored.
func createShells(f *shellFixture, edit func(*corev1.Pod), fail error) {
	kube := f.clusters["dev"].kube
	kube.PrependReactor("create", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		p := a.(k8stesting.CreateAction).GetObject().(*corev1.Pod).DeepCopy()
		p.UID = "uid-1"
		if edit != nil {
			edit(p)
		}
		if err := kube.Tracker().Create(a.GetResource(), p, a.GetNamespace()); err != nil {
			return true, nil, err
		}
		if fail != nil {
			return true, nil, fail
		}
		return true, p, nil
	})
}

// deletedUIDs records the UID each delete requires, and enforces it as the
// API server does.
func deletedUIDs(f *shellFixture) func() []string {
	var mu sync.Mutex
	var uids []string
	kube := f.clusters["dev"].kube
	kube.PrependReactor("delete", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		del := a.(k8stesting.DeleteActionImpl)
		want := ""
		if pre := del.DeleteOptions.Preconditions; pre != nil && pre.UID != nil {
			want = string(*pre.UID)
		}
		mu.Lock()
		uids = append(uids, want)
		mu.Unlock()
		o, err := kube.Tracker().Get(a.GetResource(), a.GetNamespace(), del.GetName())
		if err == nil && want != "" && string(o.(*corev1.Pod).UID) != want {
			return true, nil, apierrors.NewConflict(corev1.Resource("pods"), del.GetName(), errors.New("precondition failed"))
		}
		return false, nil, nil
	})
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), uids...)
	}
}

func TestNodeShellDeleteSparesAReplacementPod(t *testing.T) {
	ctx := context.Background()
	f := newShellFixture(t, running, shellNode)
	enableNodeShell(t, f)
	createShells(f, nil, nil)
	uids := deletedUIDs(f)
	id, pod := openShellPod(t, f)

	// Another pod takes the name before the delete.
	tracker := f.clusters["dev"].kube.Tracker()
	require.NoError(t, tracker.Delete(podsGVR.ToSchema(), nodeShellNamespace, pod.Name))
	require.NoError(t, tracker.Create(podsGVR.ToSchema(), &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: pod.Name, Namespace: nodeShellNamespace, UID: "uid-2"}}, nodeShellNamespace))
	require.NoError(t, f.core.CloseSession(ctx, id))
	closedEvent(t, f.fixture, id)
	assert.Equal(t, []string{"uid-1"}, uids())
	assert.Equal(t, []string{pod.Name}, shellPodNames(t, f))
	_, ok := leftover(f)
	assert.False(t, ok, "the original pod is gone")
}

// After a create that did not answer, only the pod that call made is deleted.
func TestNodeShellAmbiguousCreate(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*corev1.Pod)
		left int
	}{
		"ours":           {nil, 0},
		"another's name": {func(p *corev1.Pod) { p.Annotations = nil }, 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := newShellFixture(t, running, shellNode)
			enableNodeShell(t, f)
			createShells(f, tc.edit, errors.New("connection reset by peer"))
			uids := deletedUIDs(f)
			_, err := f.core.OpenNodeShell(context.Background(), shellNodeRef)
			require.Error(t, err)
			require.Eventually(t, func() bool { return f.core.sessions.Count() == 0 }, 5*time.Second, time.Millisecond)
			assert.Len(t, shellPodNames(t, f), tc.left)
			if tc.left == 0 {
				assert.Equal(t, []string{"uid-1"}, uids())
			} else {
				assert.Empty(t, uids())
			}
		})
	}
}

// reconnect runs the connect hooks, without the orphan cleanup.
func reconnect(t *testing.T, f *shellFixture) {
	t.Helper()
	require.NoError(t, os.Remove(filepath.Join(f.core.dir, ownerFile)))
	require.NoError(t, f.core.DisconnectCluster(context.Background(), "dev"))
	_, err := f.core.clusters.Connect(context.Background(), "dev")
	require.NoError(t, err)
}

// A connect during the backoff tries at once: the delete is not left to a
// later one.
func TestNodeShellReconnectDuringBackoffDeletes(t *testing.T) {
	f := newShellFixture(t, running, shellNode)
	f.core.shellRetry = []time.Duration{time.Hour}
	enableNodeShell(t, f)
	id, _ := openShellPod(t, f)
	failing := failDeletes(f, 1)
	require.NoError(t, f.core.CloseSession(context.Background(), id))
	require.Eventually(t, func() bool { return failing.Load() == 0 }, 5*time.Second, time.Millisecond)
	reconnect(t, f)
	gone(t, f)
}

func TestNodeShellFailedOrphanDeleteIsReportedAndRetried(t *testing.T) {
	ctx := context.Background()
	f := newShellFixture(t, running, shellNode)
	f.core.shellRetry = []time.Duration{time.Millisecond}
	enableNodeShell(t, f)
	owner, err := f.core.ownerID(true)
	require.NoError(t, err)
	_, err = f.clusters["dev"].kube.CoreV1().Pods(nodeShellNamespace).Create(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: "orphan", UID: "uid-o", Labels: map[string]string{nodeShellLabel: "true", ownerLabel: owner},
	}}, metav1.CreateOptions{})
	require.NoError(t, err)
	failing := failDeletes(f, -1)
	require.NoError(t, f.core.ConnectCluster(ctx, "dev"))
	require.Eventually(t, func() bool { _, ok := leftover(f); return ok }, 5*time.Second, time.Millisecond)
	ev, _ := leftover(f)
	assert.Contains(t, ev.Error.Message, "orphan")

	failing.Store(0)
	reconnect(t, f)
	gone(t, f)
}

func TestNodeShellDeleteWithRejectedCredentialsExpiresTheCluster(t *testing.T) {
	f := newShellFixture(t, running, shellNode)
	f.core.shellRetry = []time.Duration{time.Millisecond, time.Millisecond}
	enableNodeShell(t, f)
	id, _ := openShellPod(t, f)
	var mu sync.Mutex
	deletes := 0
	f.clusters["dev"].kube.PrependReactor("delete", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		mu.Lock()
		defer mu.Unlock()
		deletes++
		return true, nil, apierrors.NewUnauthorized("token expired")
	})
	require.NoError(t, f.core.CloseSession(context.Background(), id))
	require.Eventually(t, func() bool { _, ok := leftover(f); return ok }, 5*time.Second, time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, deletes)
	assert.True(t, authExpired(f.fixture))
}
