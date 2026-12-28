package stream

import (
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
)

func TestSubscribeObjectReusesClusterWideInformer(t *testing.T) {
	f := newHubFixture(t, 2000, map[string][]runtime.Object{"c1": threePods()})
	_, err := f.hub.Subscribe(f.ctx(), Query{Clusters: []string{"c1"}, GVR: podGVR})
	require.NoError(t, err)
	require.Equal(t, 1, f.mgr.ActiveCount())

	id, err := f.hub.SubscribeObject(f.ctx(), ObjectRef{Cluster: "c1", GVR: podGVR, Namespace: "default", Name: "a"})
	require.NoError(t, err)

	require.Equal(t, 1, f.mgr.ActiveCount(), "no second informer for an object the cluster-wide one holds")
	lists := 0
	for _, a := range f.dyn["c1"].Actions() {
		if a.GetVerb() == "list" {
			lists++
		}
	}
	require.Equal(t, 1, lists)
	require.Len(t, f.rec.of(id, EventObject), 1)
}
