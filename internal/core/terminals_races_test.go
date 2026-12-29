package core

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/ops"
)

func writes(f *shellFixture) (n int) {
	for _, a := range f.clusters["dev"].kube.Actions() {
		if a.GetVerb() == "create" || a.GetVerb() == "patch" {
			n++
		}
	}
	return n
}

// A guard or connection change while the pod or node is being read stops the
// write that would follow.
func TestNoWriteAfterTheClusterChangesDuringPreparation(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]struct {
		do   func(*shellFixture) error
		code apierr.Code
	}{
		"read-only": {func(f *shellFixture) error {
			return f.core.SetClusterTags(ctx, "dev", config.ClusterTags{ReadOnly: true, NodeShell: true})
		}, apierr.Forbidden},
		"disconnected": {func(f *shellFixture) error { return f.core.DisconnectCluster(ctx, "dev") }, apierr.Unreachable},
		"page reload":  {func(f *shellFixture) error { return f.core.FrontendReady(ctx) }, apierr.Invalid},
	} {
		for resource, open := range map[string]func(*shellFixture) error{
			"pods": func(f *shellFixture) error {
				_, err := f.core.OpenDebug(ctx, ops.DebugRequest{Cluster: "dev", Namespace: "default", Pod: "p1"})
				return err
			},
			"nodes": func(f *shellFixture) error {
				_, err := f.core.OpenNodeShell(ctx, shellNodeRef)
				return err
			},
		} {
			t.Run(name+"/"+resource, func(t *testing.T) {
				f := newShellFixture(t, running, targetPod(), shellNode)
				enableNodeShell(t, f)
				var once atomic.Bool
				f.clusters["dev"].kube.PrependReactor("get", resource, func(k8stesting.Action) (bool, runtime.Object, error) {
					if once.CompareAndSwap(false, true) {
						require.NoError(t, change.do(f))
					}
					return false, nil, nil
				})
				err := open(f)
				require.Error(t, err)
				assert.Equal(t, change.code, codeOf(t, err))
				assert.Zero(t, writes(f))
			})
		}
	}
}

// A page that reloaded while its open call was still reading the workload has
// no tab for the session.
func TestOpenFromAReloadedPageStartsNothing(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	addKube(t, f, "dev", deploymentObj(1))
	var started atomic.Bool
	f.core.multiLogsFn = func(ctx context.Context, _ kubernetes.Interface, _ ops.MultiLogsRequest, _ string, _ func(ops.MultiLog), _ ops.MultiOptions) error {
		started.Store(true)
		<-ctx.Done()
		return ctx.Err()
	}
	f.clusters["dev"].kube.PrependReactor("get", "deployments", func(k8stesting.Action) (bool, runtime.Object, error) {
		require.NoError(t, f.core.FrontendReady(ctx))
		return false, nil, nil
	})
	_, err := f.core.OpenMultiLogs(ctx, ops.MultiLogsRequest{Cluster: "dev", Namespace: "default", Resource: "deployments", Name: "web", Follow: true})
	require.Error(t, err)
	assert.Zero(t, f.core.sessions.Count())
	assert.False(t, started.Load())
}

// The command may end after the poll saw it running and before the attach.
func TestDebugCommandThatExitsBeforeAttachShowsItsLogs(t *testing.T) {
	for name, exits := range map[string]bool{"exited": true, "still running": false} {
		t.Run(name, func(t *testing.T) {
			f := newShellFixture(t, running, targetPod())
			var attached atomic.Bool
			f.core.attachFn = func(context.Context, *rest.Config, kubernetes.Interface, ops.ExecRequest, *ops.Session, func([]byte)) error {
				attached.Store(true)
				return errors.New("unable to upgrade connection: container not found")
			}
			kube := f.clusters["dev"].kube
			kube.PrependReactor("get", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
				if !exits || !attached.Load() || a.GetSubresource() != "" {
					return false, nil, nil
				}
				o, err := kube.Tracker().Get(a.GetResource(), a.GetNamespace(), "p1")
				if err != nil {
					return true, nil, err
				}
				p := o.(*corev1.Pod).DeepCopy()
				for _, c := range p.Spec.EphemeralContainers {
					p.Status.EphemeralContainerStatuses = []corev1.ContainerStatus{{Name: c.Name, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Completed"}}}}
				}
				return true, p, nil
			})
			id, err := f.core.OpenDebug(context.Background(), ops.DebugRequest{Cluster: "dev", Namespace: "default", Pod: "p1", Command: []string{"ps"}})
			require.NoError(t, err)
			ev := closedEvent(t, f.fixture, id)
			var out strings.Builder
			for _, e := range sessionEvents(f.fixture, id) {
				out.WriteString(e.Data)
			}
			if exits {
				assert.Nil(t, ev.Error)
				assert.Contains(t, out.String(), "fake logs")
				return
			}
			require.NotNil(t, ev.Error)
			assert.Contains(t, ev.Error.Message, "unable to upgrade connection")
		})
	}
}

var errPlugin = errors.New("getting credentials: exec: executable aws failed with exit code 255")

func execAuthConn(t *testing.T, f *fixture) *cluster.Conn {
	t.Helper()
	conn, ok := f.core.clusters.Get("dev")
	require.True(t, ok)
	conn.ExecAuth = true
	return conn
}

func authExpired(f *fixture) bool {
	return slices.ContainsFunc(f.core.clusters.List(), func(i cluster.Info) bool { return i.ID == "dev" && i.State == cluster.AuthExpired })
}

// A failing credential plugin is run once, not once per poll.
func TestShellStartupStopsOnACredentialFailure(t *testing.T) {
	f := newShellFixture(t, running, targetPod())
	f.core.shellStartTimeout = 200 * time.Millisecond
	execAuthConn(t, f.fixture)
	var gets atomic.Int64
	f.clusters["dev"].kube.PrependReactor("get", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		if gets.Add(1) == 1 {
			return false, nil, nil // addDebugContainer's read
		}
		return true, nil, errPlugin
	})
	id, err := f.core.OpenDebug(context.Background(), ops.DebugRequest{Cluster: "dev", Namespace: "default", Pod: "p1"})
	require.NoError(t, err)
	closedEvent(t, f.fixture, id)
	assert.EqualValues(t, 2, gets.Load())
	assert.True(t, authExpired(f.fixture))
}

func TestMultiLogsCredentialFailureExpiresTheCluster(t *testing.T) {
	f := newFixture(t)
	addKube(t, f, "dev", targetPod())
	execAuthConn(t, f)
	var watches atomic.Int64
	f.clusters["dev"].kube.PrependWatchReactor("pods", func(k8stesting.Action) (bool, watch.Interface, error) {
		watches.Add(1)
		return true, nil, errPlugin
	})
	id, err := f.core.OpenMultiLogs(context.Background(), ops.MultiLogsRequest{Cluster: "dev", Namespace: "default", Selector: "app=web", Follow: true})
	if err == nil {
		closedEvent(t, f, id)
	}
	require.Eventually(t, func() bool { return authExpired(f) }, 5*time.Second, time.Millisecond)
	assert.EqualValues(t, 1, watches.Load())
}
