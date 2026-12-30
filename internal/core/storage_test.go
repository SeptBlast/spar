package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/stream"
)

const gib = int64(1 << 30)

func claim(ns, name, class, request string, phase corev1.PersistentVolumeClaimPhase) *corev1.PersistentVolumeClaim {
	c := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: corev1.PersistentVolumeClaimSpec{
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(request)},
			},
		},
		Status: corev1.PersistentVolumeClaimStatus{Phase: phase},
	}
	if class != "" {
		c.Spec.StorageClassName = &class
	}
	if phase == corev1.ClaimBound {
		c.Status.Capacity = c.Spec.Resources.Requests
	}
	return c
}

func mountingPod(ns, name, node, claimName string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: corev1.PodSpec{NodeName: node, Volumes: []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claimName},
		}}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
}

func class(name, provisioner string) *storagev1.StorageClass {
	return &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: name}, Provisioner: provisioner}
}

func seedKube(t *testing.T, f *fixture, objs ...runtime.Object) {
	t.Helper()
	for _, o := range objs {
		require.NoError(t, f.clusters["dev"].kube.Tracker().Add(o))
	}
}

func statsOf(volumes ...string) []byte {
	out := ""
	for i, v := range volumes {
		if i > 0 {
			out += ","
		}
		out += v
	}
	return []byte(`{"pods":[{"volume":[` + out + `]}]}`)
}

func volumeJSON(ns, name string, used, capacity int64) string {
	return fmt.Sprintf(`{"pvcRef":{"namespace":%q,"name":%q},"usedBytes":%d,"capacityBytes":%d,"availableBytes":%d,"inodesUsed":3,"inodes":100}`,
		ns, name, used, capacity, capacity-used)
}

func fakeStats(f *fixture, fn func(node string) ([]byte, error)) *atomic.Int64 {
	var calls atomic.Int64
	f.core.nodeStats = func(_ context.Context, _ *cluster.Conn, node string) ([]byte, error) {
		calls.Add(1)
		return fn(node)
	}
	return &calls
}

func fail(f *fixture, verb, res string, err error) {
	f.clusters["dev"].kube.PrependReactor(verb, res, func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, err
	})
}

func forbidden(res string) error {
	return k8serrors.NewForbidden(schema.GroupResource{Resource: res}, "", errors.New("rbac"))
}

func TestStorageSummaryTotalsByClassAndAddsUsage(t *testing.T) {
	f := newFixture(t)
	yes, del := true, corev1.PersistentVolumeReclaimDelete
	gp3 := class("gp3", "ebs.csi.aws.com")
	gp3.Annotations = map[string]string{defaultClassAnnotation: "true"}
	gp3.ReclaimPolicy, gp3.AllowVolumeExpansion = &del, &yes
	succeeded := mountingPod("ml", "done", "n9", "a")
	succeeded.Status.Phase = corev1.PodSucceeded
	ephemeral := mountingPod("ml", "eph", "n2", "")
	ephemeral.Spec.Volumes[0].VolumeSource = corev1.VolumeSource{Ephemeral: &corev1.EphemeralVolumeSource{}}
	q := resource.MustParse("100Gi")
	seedKube(t, f,
		gp3, class("lvm", "topolvm.io"),
		claim("ml", "a", "gp3", "20Gi", corev1.ClaimBound),
		claim("ml", "b", "gp3", "5Gi", corev1.ClaimPending),
		claim("ml", "c", "lvm", "1Gi", corev1.ClaimLost),
		claim("ml", "d", "", "1Gi", corev1.ClaimPending),
		claim("ml", "e", "gone", "1Gi", corev1.ClaimPending),
		mountingPod("ml", "p1", "n1", "a"), mountingPod("ml", "p2", "n1", "a"), succeeded, ephemeral,
		mountingPod("ml", "unscheduled", "", "b"),
		&storagev1.CSIStorageCapacity{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "z1"}, StorageClassName: "lvm", Capacity: &q},
		&storagev1.CSIStorageCapacity{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "z2"}, StorageClassName: "lvm", Capacity: &q},
		&storagev1.CSIStorageCapacity{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "z3"}, StorageClassName: "gp3"},
	)
	calls := fakeStats(f, func(node string) ([]byte, error) {
		if node == "n2" {
			return statsOf(), nil
		}
		return statsOf(
			`{"name":"tmp","usedBytes":1,"capacityBytes":2}`,
			volumeJSON("ml", "a", 5*gib, 19*gib),
			`{"pvcRef":{"namespace":"ml","name":"b"}}`,
			volumeJSON("other", "unknown", 1, 2),
		), nil
	})

	s, err := f.core.StorageSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	assert.EqualValues(t, 2, calls.Load(), "one call per node with a running pod mounting a claim")
	assert.Empty(t, s.UsageError)
	assert.Empty(t, s.Notices)
	assert.Equal(t, map[string]VolumeUsage{
		"ml/a": {UsedBytes: 5 * gib, CapacityBytes: 19 * gib, AvailableBytes: 14 * gib, InodesUsed: 3, Inodes: 100},
	}, s.Volumes)
	assert.Equal(t, []StorageClassUsage{
		{Name: "", Provisioner: noProvisioner, Claims: 1, Pending: 1, RequestedBytes: gib},
		{Name: "gone", Provisioner: noProvisioner, Claims: 1, Pending: 1, RequestedBytes: gib},
		{
			Name: "gp3", Provisioner: "ebs.csi.aws.com", Default: true, ReclaimPolicy: "Delete", AllowExpansion: true,
			Claims: 2, Bound: 1, Pending: 1, RequestedBytes: 25 * gib, CapacityBytes: 20 * gib,
			UsedBytes: 5 * gib, UsedCapacityBytes: 19 * gib, UsedClaims: 1,
		},
		{Name: "lvm", Provisioner: "topolvm.io", Claims: 1, Lost: 1, RequestedBytes: gib, PoolBytes: 200 * gib, PoolReported: true},
	}, s.Classes)
}

func TestStorageSummaryRefusedStatsAreANotice(t *testing.T) {
	f := newFixture(t)
	seedKube(t, f, claim("ml", "a", "gp3", "1Gi", corev1.ClaimBound))
	for i := range 40 {
		seedKube(t, f, mountingPod("ml", fmt.Sprintf("p%d", i), fmt.Sprintf("n%02d", i), "a"))
	}
	calls := fakeStats(f, func(string) ([]byte, error) { return nil, forbidden("nodes") })

	s, err := f.core.StorageSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	assert.Equal(t, usageNeedsProxy, s.UsageError)
	assert.LessOrEqual(t, calls.Load(), int64(2*statsConcurrency), "a refusal stops the fan-out")
	require.Len(t, s.Classes, 1)
	assert.Equal(t, gib, s.Classes[0].CapacityBytes, "claim numbers are still complete")
	assert.Empty(t, s.Volumes)
}

func TestStorageSummaryFailingNodesDoNotFailTheCall(t *testing.T) {
	f := newFixture(t)
	seedKube(t, f, claim("ml", "a", "gp3", "1Gi", corev1.ClaimBound))
	for _, n := range []string{"ok", "bad1", "bad2", "bad3", "bad4"} {
		seedKube(t, f, mountingPod("ml", "p-"+n, n, "a"))
	}
	fakeStats(f, func(node string) ([]byte, error) {
		switch node {
		case "ok":
			return statsOf(volumeJSON("ml", "a", 1, 2)), nil
		case "bad1":
			return []byte("not json"), nil
		case "bad2":
			return nil, errors.New("reset")
		}
		return nil, errors.New("timeout")
	})

	s, err := f.core.StorageSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	assert.Equal(t, "4 of 5 nodes did not report volume usage (bad1, bad2, bad3, …)", s.UsageError)
	assert.Contains(t, s.Volumes, "ml/a")
}

func TestStorageSummaryWithoutOptionalAccess(t *testing.T) {
	f := newFixture(t)
	seedKube(t, f, claim("ml", "a", "gp3", "1Gi", corev1.ClaimBound))
	fail(f, "list", "storageclasses", forbidden("storageclasses"))
	fail(f, "list", "csistoragecapacities", forbidden("csistoragecapacities"))
	fail(f, "list", "pods", forbidden("pods"))

	s, err := f.core.StorageSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	require.Len(t, s.Classes, 1)
	assert.Equal(t, unknownProvisioner, s.Classes[0].Provisioner)
	assert.False(t, s.Classes[0].PoolReported)
	assert.Equal(t, []string{
		"No permission to list StorageClasses: providers are unknown",
		"No permission to list CSIStorageCapacity: pool free capacity is unknown",
	}, s.Notices)
	assert.Equal(t, "Volume usage needs permission to list pods", s.UsageError)
}

func TestStorageSummaryReportsBrokenOptionalReads(t *testing.T) {
	f := newFixture(t)
	seedKube(t, f, claim("ml", "a", "gp3", "1Gi", corev1.ClaimBound))
	fail(f, "list", "storageclasses", k8serrors.NewInternalError(errors.New("boom")))
	fail(f, "list", "csistoragecapacities", k8serrors.NewInternalError(errors.New("boom")))
	fail(f, "list", "pods", k8serrors.NewInternalError(errors.New("boom")))

	s, err := f.core.StorageSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	require.Len(t, s.Notices, 2)
	assert.Contains(t, s.Notices[0], "StorageClasses could not be read")
	assert.Contains(t, s.Notices[1], "Pool capacity could not be read")
	assert.Equal(t, unknownProvisioner, s.Classes[0].Provisioner)
	assert.Contains(t, s.UsageError, "Volume usage is unavailable")
}

func TestStorageSummaryErrors(t *testing.T) {
	for _, res := range []string{"storageclasses", "persistentvolumeclaims", "csistoragecapacities", "pods", "nodes"} {
		t.Run("expired credential at "+res, func(t *testing.T) {
			f := newFixture(t)
			seedKube(t, f, claim("ml", "a", "gp3", "1Gi", corev1.ClaimBound), mountingPod("ml", "p", "n1", "a"))
			fail(f, "list", res, k8serrors.NewUnauthorized("expired"))
			_, err := f.core.StorageSummary(context.Background(), "dev", nil)
			require.Error(t, err)
			assert.Equal(t, apierr.AuthExpired, codeOf(t, err))
		})
	}

	f := newFixtureWith(t, false)
	_, err := f.core.StorageSummary(context.Background(), "dev", nil)
	assert.Equal(t, apierr.Unreachable, codeOf(t, err))
	assert.Zero(t, f.dials.Load(), "a read never dials")
}

func TestStorageSummaryNamespaces(t *testing.T) {
	seeded := func(t *testing.T) *fixture {
		f := newFixture(t)
		seedKube(t, f,
			claim("a", "one", "gp3", "1Gi", corev1.ClaimBound), claim("b", "two", "gp3", "2Gi", corev1.ClaimBound),
			mountingPod("a", "p1", "n1", "one"), mountingPod("b", "p2", "n2", "two"),
		)
		return f
	}
	for name, clusterWide := range map[string]bool{"cluster-wide access": true, "namespaced access": false} {
		t.Run(name, func(t *testing.T) {
			f := seeded(t)
			f.clusters["dev"].kube.PrependReactor("create", "selfsubjectaccessreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
				r := a.(k8stesting.CreateAction).GetObject().(*authv1.SelfSubjectAccessReview)
				r.Status.Allowed = clusterWide || r.Spec.ResourceAttributes.Namespace != ""
				return true, r, nil
			})
			var asked []string
			fakeStats(f, func(node string) ([]byte, error) {
				asked = append(asked, node)
				return statsOf(volumeJSON("a", "one", 1, 2), volumeJSON("b", "two", 1, 2)), nil
			})

			s, err := f.core.StorageSummary(context.Background(), "dev", []string{"a", "a"})
			require.NoError(t, err)
			require.Len(t, s.Classes, 1)
			assert.Equal(t, 1, s.Classes[0].Claims)
			assert.Equal(t, []string{"n1"}, asked)
			assert.Equal(t, []string{"a/one"}, slices.Collect(maps.Keys(s.Volumes)), "other namespaces' claims are left out")
			assert.Empty(t, s.Notices)

			if !clusterWide {
				_, err = f.core.StorageSummary(context.Background(), "dev", nil)
				assert.Equal(t, apierr.Forbidden, codeOf(t, err))
			}
		})
	}
}

func TestStorageSummaryReadsARunningPodInformer(t *testing.T) {
	p, err := runtime.DefaultUnstructuredConverter.ToUnstructured(mountingPod("ml", "cached", "n1", "a"))
	require.NoError(t, err)
	u := &unstructured.Unstructured{Object: p}
	u.SetAPIVersion("v1")
	u.SetKind("Pod")
	f := newFixture(t, u)
	seedKube(t, f, claim("ml", "a", "gp3", "1Gi", corev1.ClaimBound))
	_, err = f.core.Subscribe(context.Background(), stream.Query{Clusters: []string{"dev"}, GVR: podGVR})
	require.NoError(t, err)
	fakeStats(f, func(string) ([]byte, error) { return statsOf(volumeJSON("ml", "a", 1, 2)), nil })

	// The pod exists only in the informer, cluster-wide or filtered to "ml".
	for _, namespaces := range [][]string{nil, {"ml"}} {
		s, err := f.core.StorageSummary(context.Background(), "dev", namespaces)
		require.NoError(t, err)
		assert.Contains(t, s.Volumes, "ml/a", "namespaces %v", namespaces)
	}
}

func TestStorageSummaryIgnoresBlockVolumes(t *testing.T) {
	f := newFixture(t)
	block := claim("ml", "raw", "gp3", "100Gi", corev1.ClaimBound)
	mode := corev1.PersistentVolumeBlock
	block.Spec.VolumeMode = &mode
	seedKube(t, f, block, claim("ml", "fs", "gp3", "1Gi", corev1.ClaimBound), mountingPod("ml", "p", "n1", "raw"))
	fakeStats(f, func(string) ([]byte, error) {
		// What a kubelet sends for a driver that reports only a total.
		return statsOf(volumeJSON("ml", "raw", 0, 100*gib), volumeJSON("ml", "fs", 1, 2)), nil
	})

	s, err := f.core.StorageSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"ml/fs"}, slices.Collect(maps.Keys(s.Volumes)))
	assert.Equal(t, 1, s.Classes[0].UsedClaims)
	assert.Equal(t, int64(2), s.Classes[0].UsedCapacityBytes)
}

func TestStorageSummarySharedFilesystemSizesDoNotOverflow(t *testing.T) {
	f := newFixture(t)
	const efs = "9223372036853727232"
	q := resource.MustParse(efs)
	seedKube(t, f,
		claim("ml", "a", "efs", efs, corev1.ClaimBound), claim("ml", "b", "efs", efs, corev1.ClaimBound),
		class("efs", "efs.csi.aws.com"), mountingPod("ml", "p", "n1", "a"),
		&storagev1.CSIStorageCapacity{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "z1"}, StorageClassName: "efs", Capacity: &q},
		&storagev1.CSIStorageCapacity{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "z2"}, StorageClassName: "efs", Capacity: &q},
	)
	fakeStats(f, func(string) ([]byte, error) {
		return statsOf(
			volumeJSON("ml", "a", math.MaxInt64-1, math.MaxInt64),
			volumeJSON("ml", "b", math.MaxInt64-1, math.MaxInt64),
		), nil
	})

	s, err := f.core.StorageSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	c := s.Classes[0]
	for name, got := range map[string]int64{
		"requested": c.RequestedBytes, "capacity": c.CapacityBytes, "used": c.UsedBytes,
		"used capacity": c.UsedCapacityBytes, "pool": c.PoolBytes,
	} {
		assert.Equal(t, int64(math.MaxInt64), got, name)
	}
}

func TestStorageSummarySkipsOnlyTheOutOfRangeVolume(t *testing.T) {
	f := newFixture(t)
	seedKube(t, f, claim("ml", "a", "gp3", "1Gi", corev1.ClaimBound), claim("ml", "b", "gp3", "1Gi", corev1.ClaimBound),
		mountingPod("ml", "p", "n1", "a"))
	fakeStats(f, func(string) ([]byte, error) {
		return statsOf(
			`{"pvcRef":{"namespace":"ml","name":"a"},"usedBytes":18446744073709551615,"capacityBytes":2}`,
			volumeJSON("ml", "b", 1, 2),
		), nil
	})

	s, err := f.core.StorageSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	assert.Empty(t, s.UsageError)
	assert.Equal(t, []string{"ml/b"}, slices.Collect(maps.Keys(s.Volumes)))
}

func TestStorageSummaryDoesNotAskNotReadyNodes(t *testing.T) {
	f := newFixture(t)
	node := func(name string, ready corev1.ConditionStatus) *corev1.Node {
		return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: ready}},
		}}
	}
	seedKube(t, f, claim("ml", "a", "gp3", "1Gi", corev1.ClaimBound),
		node("up", corev1.ConditionTrue), node("down", corev1.ConditionUnknown),
		mountingPod("ml", "p1", "up", "a"), mountingPod("ml", "p2", "down", "a"))
	var asked []string
	fakeStats(f, func(n string) ([]byte, error) {
		asked = append(asked, n)
		return statsOf(volumeJSON("ml", "a", 1, 2)), nil
	})

	s, err := f.core.StorageSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"up"}, asked)
	assert.Equal(t, "1 of 2 nodes did not report volume usage (down)", s.UsageError)
}

func TestStorageSummaryPartialNamespaceAccess(t *testing.T) {
	f := newFixture(t)
	seedKube(t, f,
		claim("a", "one", "gp3", "1Gi", corev1.ClaimBound), claim("b", "two", "gp3", "1Gi", corev1.ClaimBound),
		mountingPod("a", "p1", "n1", "one"), mountingPod("b", "p2", "n2", "two"),
	)
	// Claims of "a" and "b" may be listed, of "c" not; pods of "b" not.
	f.clusters["dev"].kube.PrependReactor("create", "selfsubjectaccessreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		r := a.(k8stesting.CreateAction).GetObject().(*authv1.SelfSubjectAccessReview)
		r.Status.Allowed = r.Spec.ResourceAttributes.Namespace == "a" || r.Spec.ResourceAttributes.Namespace == "b"
		return true, r, nil
	})
	f.clusters["dev"].kube.PrependReactor("list", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		return a.GetNamespace() == "b", nil, forbidden("pods")
	})
	fakeStats(f, func(string) ([]byte, error) { return statsOf(volumeJSON("a", "one", 1, 2)), nil })

	s, err := f.core.StorageSummary(context.Background(), "dev", []string{"c", "b", "a"})
	require.NoError(t, err)
	assert.Equal(t, []string{"No permission to list claims in c: they are left out"}, s.Notices)
	assert.Equal(t, "No permission to list pods in b: usage of their claims is unknown", s.UsageError)
	assert.Equal(t, []string{"a/one"}, slices.Collect(maps.Keys(s.Volumes)))
}

// proxyKube sends the node proxy to a real REST client and everything else to
// the fake one.
type proxyKube struct {
	kubernetes.Interface
	rest rest.Interface
}

func (p proxyKube) CoreV1() typedcorev1.CoreV1Interface {
	return proxyCore{p.Interface.CoreV1(), p.rest}
}

type proxyCore struct {
	typedcorev1.CoreV1Interface
	rest rest.Interface
}

func (p proxyCore) RESTClient() rest.Interface { return p.rest }

// proxyFixture has one claim mounted on the given nodes, whose kubelet stats
// are answered by handler over HTTP.
func proxyFixture(t *testing.T, handler http.HandlerFunc, nodes ...string) *fixture {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL, QPS: 1000, Burst: 1000})
	require.NoError(t, err)
	f := newFixture(t)
	conn, ok := f.core.clusters.Get("dev")
	require.True(t, ok)
	conn.Kube = proxyKube{conn.Kube, client.CoreV1().RESTClient()}
	seedKube(t, f, claim("ml", "a", "gp3", "1Gi", corev1.ClaimBound))
	for _, n := range nodes {
		seedKube(t, f, mountingPod("ml", "p-"+n, n, "a"))
	}
	return f
}

func TestStorageSummaryReadsTheNodeProxy(t *testing.T) {
	var mu sync.Mutex
	var requests []string
	f := proxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.Path)
		mu.Unlock()
		_, _ = w.Write(statsOf(volumeJSON("ml", "a", 1, 2)))
	}, "n1")

	s, err := f.core.StorageSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"GET /api/v1/nodes/n1/proxy/stats/summary"}, requests)
	assert.Contains(t, s.Volumes, "ml/a")
}

func TestStorageSummaryStopsAfterAnUnauthorizedKubelet(t *testing.T) {
	var requests atomic.Int64
	nodes := make([]string, 40)
	for i := range nodes {
		nodes[i] = fmt.Sprintf("n%02d", i)
	}
	f := proxyFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
	}, nodes...)

	s, err := f.core.StorageSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	assert.Equal(t, usageRejected, s.UsageError)
	first := requests.Load()
	assert.LessOrEqual(t, first, int64(2*statsConcurrency), "an unauthorized reply stops the fan-out")

	s, err = f.core.StorageSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	assert.Equal(t, usageRejected, s.UsageError)
	assert.Equal(t, first, requests.Load(), "the second call must not ask again")
	for _, c := range f.core.clusters.List() {
		if c.ID == "dev" {
			assert.Equal(t, cluster.Ready, c.State, "a kubelet's 401 is not the user's credential")
		}
	}

	// A new connection asks again.
	require.NoError(t, f.core.DisconnectCluster(context.Background(), "dev"))
	require.NoError(t, f.core.ConnectCluster(context.Background(), "dev"))
	calls := fakeStats(f, func(string) ([]byte, error) { return statsOf(), nil })
	_, err = f.core.StorageSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	assert.EqualValues(t, len(nodes), calls.Load())
}

func TestStorageSummaryTellsAKubeletRefusalFromTheAPIServers(t *testing.T) {
	nodes := []string{"bad"}
	for i := range 20 {
		nodes = append(nodes, fmt.Sprintf("n%02d", i))
	}
	t.Run("kubelet", func(t *testing.T) {
		var requests atomic.Int64
		f := proxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			if strings.Contains(r.URL.Path, "/nodes/bad/") {
				http.Error(w, "Forbidden (user=kube-apiserver, resource=nodes, subresource=stats)", http.StatusForbidden)
				return
			}
			_, _ = w.Write(statsOf(volumeJSON("ml", "a", 1, 2)))
		}, nodes...)

		s, err := f.core.StorageSummary(context.Background(), "dev", nil)
		require.NoError(t, err)
		assert.Equal(t, "1 of 21 nodes did not report volume usage (bad)", s.UsageError)
		assert.EqualValues(t, 21, requests.Load())
	})
	t.Run("API server", func(t *testing.T) {
		f := proxyFixture(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403,` +
				`"message":"nodes \"bad\" is forbidden","details":{"name":"bad","kind":"nodes"}}`))
		}, nodes...)

		s, err := f.core.StorageSummary(context.Background(), "dev", nil)
		require.NoError(t, err)
		assert.Equal(t, usageNeedsProxy, s.UsageError)
	})
}

func TestStorageSummaryBoundsTheStatsReply(t *testing.T) {
	f := proxyFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(statsOf(volumeJSON("ml", "a", 1, 2)))
		_, _ = w.Write(bytes.Repeat([]byte(" "), maxStatsBytes))
	}, "n1")

	s, err := f.core.StorageSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	assert.Equal(t, "1 of 1 nodes did not report volume usage (n1)", s.UsageError)
	assert.Empty(t, s.Volumes)
}

func TestReadStatsStopsOneBytePastTheLimit(t *testing.T) {
	r := bytes.NewReader(make([]byte, maxStatsBytes+1<<20))
	_, err := readStats(r)
	require.Error(t, err)
	assert.Equal(t, maxStatsBytes+1, int(r.Size())-r.Len(), "bytes consumed")

	raw, err := readStats(bytes.NewReader(make([]byte, maxStatsBytes)))
	require.NoError(t, err)
	assert.Len(t, raw, maxStatsBytes)
}
