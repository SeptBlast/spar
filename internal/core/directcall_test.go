package core

import (
	"context"
	"errors"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cache"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/stream"
)

func stateOf(f *fixture, id string) cluster.State {
	for _, i := range f.core.clusters.List() {
		if i.ID == id {
			return i.State
		}
	}
	return ""
}

func unauthorized(k8stesting.Action) (bool, runtime.Object, error) {
	return true, nil, apierrors.NewUnauthorized("token expired")
}

func TestDirectCallsRejectedCredentialsExpireCluster(t *testing.T) {
	ctx := context.Background()
	cm := stream.ObjectRef{Cluster: "dev", GVR: cmGVR, Namespace: "default", Name: "cm1"}
	node := stream.ObjectRef{Cluster: "dev", GVR: nodeGVR, Name: "h1"}
	pod := stream.ObjectRef{Cluster: "dev", GVR: podsGVR, Namespace: "default", Name: "p"}
	for name, tt := range map[string]struct {
		break_ func(*fakeCluster)
		call   func(*Core) error
	}{
		"get": {
			func(fc *fakeCluster) { fc.dyn.PrependReactor("get", "configmaps", unauthorized) },
			func(c *Core) error { _, err := c.Get(ctx, cm, GetOptions{}); return err },
		},
		"delete": {
			func(fc *fakeCluster) { fc.dyn.PrependReactor("delete", "configmaps", unauthorized) },
			func(c *Core) error { return c.Delete(ctx, cm, DeleteOptions{}) },
		},
		"apply": {
			func(fc *fakeCluster) { fc.dyn.PrependReactor("update", "configmaps", unauthorized) },
			func(c *Core) error { _, err := c.Apply(ctx, cm, cmYAML, "5"); return err },
		},
		"events": {
			func(fc *fakeCluster) { fc.kube.PrependReactor("list", "events", unauthorized) },
			func(c *Core) error { _, err := c.Events(ctx, cm); return err },
		},
		"node resources": {
			func(fc *fakeCluster) { fc.kube.PrependReactor("get", "nodes", unauthorized) },
			func(c *Core) error { _, err := c.NodeResources(ctx, node); return err },
		},
		"cluster summary nodes": {
			func(fc *fakeCluster) { fc.kube.PrependReactor("list", "nodes", unauthorized) },
			func(c *Core) error { _, err := c.ClusterSummary(ctx, "dev"); return err },
		},
		"cluster summary pods": {
			func(fc *fakeCluster) { fc.kube.PrependReactor("list", "pods", unauthorized) },
			func(c *Core) error { _, err := c.ClusterSummary(ctx, "dev"); return err },
		},
		"pod resources": {
			func(fc *fakeCluster) { fc.kube.PrependReactor("get", "pods", unauthorized) },
			func(c *Core) error { _, err := c.PodResources(ctx, pod); return err },
		},
		"pod metrics": {
			func(fc *fakeCluster) {
				withMetricsAPI(fc)
				fc.dyn.PrependReactor("list", "pods", unauthorized)
			},
			func(c *Core) error { _, err := c.PodMetrics(ctx, "dev", nil); return err },
		},
		"pod metrics discovery": {
			func(fc *fakeCluster) { fc.disc.gvErr = apierrors.NewUnauthorized("token expired") },
			func(c *Core) error { _, err := c.PodMetrics(ctx, "dev", nil); return err },
		},
		"node metrics": {
			func(fc *fakeCluster) {
				withMetricsAPI(fc)
				fc.dyn.PrependReactor("list", "nodes", unauthorized)
			},
			func(c *Core) error { _, err := c.NodeMetrics(ctx, "dev"); return err },
		},
		"container metrics": {
			func(fc *fakeCluster) {
				withMetricsAPI(fc)
				fc.dyn.PrependReactor("list", "pods", unauthorized)
			},
			func(c *Core) error { _, err := c.ContainerMetrics(ctx, pod); return err },
		},
		"exec plugin failure": {
			func(fc *fakeCluster) {
				fc.kube.PrependReactor("list", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
					return true, nil, &url.Error{Op: "Get", URL: "https://dev", Err: errors.New("getting credentials: exec: executable aws failed with exit code 255")}
				})
			},
			func(c *Core) error { _, err := c.ClusterSummary(ctx, "dev"); return err },
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, configMap("cm1", "default", "5"))
			tt.break_(f.clusters["dev"])

			err := tt.call(f.core)

			require.Error(t, err)
			assert.Equal(t, apierr.AuthExpired, codeOf(t, err))
			assert.Equal(t, cluster.AuthExpired, stateOf(f, "dev"))
			assert.Equal(t, cluster.Ready, stateOf(f, "prod"))
		})
	}
}

func TestServerErrorMentioningExecKeepsCluster(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "5"))
	f.clusters["dev"].dyn.PrependReactor("delete", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewInternalError(errors.New("webhook: getting credentials: exec: failed"))
	})

	err := f.core.Delete(context.Background(), stream.ObjectRef{Cluster: "dev", GVR: cmGVR, Namespace: "default", Name: "cm1"}, DeleteOptions{})

	require.Error(t, err)
	assert.Equal(t, cluster.Ready, stateOf(f, "dev"))
}

func TestSessionRejectedCredentialsExpireCluster(t *testing.T) {
	for _, tt := range []struct {
		name  string
		err   error
		state cluster.State
	}{
		{"unauthorized", apierr.FromK8s(apierrors.NewUnauthorized("token expired")), cluster.AuthExpired},
		{"shell missing", apierr.New(apierr.Internal, `exec failed: exec: "bash": executable file not found`), cluster.Ready},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.core.execFn = func(context.Context, *rest.Config, kubernetes.Interface, ops.ExecRequest, *ops.Session, func([]byte)) error {
				return tt.err
			}

			id, err := f.core.OpenExec(context.Background(), ops.ExecRequest{Cluster: "dev", Namespace: "default", Pod: "p"})
			// The session may end, and drop the cluster, before OpenExec has
			// checked that it is still connected.
			if err == nil {
				require.Eventually(t, func() bool {
					_, ok := f.events.find(func(e event.Event) bool { return e.Type == "session-closed" && e.SessionID == id })
					return ok
				}, 5*time.Second, time.Millisecond)
			}

			require.Eventually(t, func() bool { return stateOf(f, "dev") == tt.state }, 5*time.Second, time.Millisecond)
		})
	}
}

// failingGroups serves stubDiscovery's lists and, while fail is set, reports
// one API group as unreadable.
type failingGroups struct {
	*stubDiscovery
	fail atomic.Bool
}

func (d *failingGroups) ServerPreferredResources() ([]*metav1.APIResourceList, error) {
	lists, err := d.stubDiscovery.ServerPreferredResources()
	if err == nil && d.fail.Load() {
		err = &discovery.ErrGroupDiscoveryFailed{Groups: map[schema.GroupVersion]error{
			{Group: "example.com", Version: "v1"}: apierrors.NewServiceUnavailable("down"),
		}}
	}
	return lists, err
}

type kubeFailingGroups struct {
	*kubefake.Clientset
	disc *failingGroups
}

func (k kubeFailingGroups) Discovery() discovery.DiscoveryInterfaces { return k.disc }

func TestPartialDiscoveryExpiresAndRefreshes(t *testing.T) {
	ctx := context.Background()
	f := newFixtureWith(t, false)
	fc := f.clusters["dev"]
	disc := &failingGroups{stubDiscovery: fc.disc}
	disc.fail.Store(true)
	fc.conn.Kube = kubeFailingGroups{Clientset: fc.kube, disc: disc}
	require.NoError(t, f.core.ConnectCluster(ctx, "dev"))

	start := time.Now()
	_, err := f.core.ListResourceTypes(ctx, "dev")
	require.NoError(t, err)
	ts := f.core.types["dev"].set
	require.NotNil(t, ts)
	assert.True(t, ts.expires.After(start) && !ts.expires.After(time.Now().Add(time.Minute)), "partial result expires within a minute: %v", ts.expires)

	calls := fc.disc.calls.Load()
	_, err = f.core.typesFor(ctx, "dev")
	require.NoError(t, err)
	assert.Equal(t, calls, fc.disc.calls.Load(), "table lookups use the partial result until it expires")

	disc.fail.Store(false)
	_, err = f.core.ListResourceTypes(ctx, "dev")
	require.NoError(t, err)
	assert.Equal(t, calls+1, fc.disc.calls.Load(), "a refresh discovers a partial result again")
	assert.Zero(t, f.core.types["dev"].set.expires)

	_, err = f.core.ListResourceTypes(ctx, "dev")
	require.NoError(t, err)
	assert.Equal(t, calls+1, fc.disc.calls.Load(), "a complete result stays cached")
}

func TestClusterSummaryUsesRunningPodInformer(t *testing.T) {
	ctx := context.Background()
	pod, err := runtime.DefaultUnstructuredConverter.ToUnstructured(gpuPod("a", "h1", corev1.PodRunning, "1", "2"))
	require.NoError(t, err)
	u := &unstructured.Unstructured{Object: pod}
	u.SetAPIVersion("v1")
	u.SetKind("Pod")
	f := newFixture(t, u)
	seed(t, f.clusters["dev"], []*corev1.Node{gpuNode("h1", "NVIDIA-H100-80GB-HBM3", "8", false, corev1.ConditionTrue)}, nil)
	h, err := f.core.cache.Acquire(ctx, cache.Key{Cluster: "dev", GVR: podsGVR})
	require.NoError(t, err)
	t.Cleanup(h.Release)
	f.clusters["dev"].kube.ClearActions()

	sum, err := f.core.ClusterSummary(ctx, "dev")

	require.NoError(t, err)
	require.Len(t, sum.GPUs, 1)
	assert.EqualValues(t, 2, sum.GPUs[0].Requested)
	for _, a := range f.clusters["dev"].kube.Actions() {
		assert.False(t, a.Matches("list", "pods"), "pods were listed again")
	}
}
