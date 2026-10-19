//go:build envtest

package envtest

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apiextclient "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

func rowsOf(t testing.TB, v any) []stream.Row {
	t.Helper()
	rows, ok := v.([]stream.Row)
	require.True(t, ok, "unexpected rows type %T", v)
	return rows
}

func TestEnvtestSubscribePodsSnapshotAndDelta(t *testing.T) {
	ctx := context.Background()
	const ns = "lifecycle"
	createNamespace(t, ns)
	for _, n := range []string{"p1", "p2", "p3"} {
		_, err := adminKube.CoreV1().Pods(ns).Create(ctx, podSpec(n, nil), metav1.CreateOptions{})
		require.NoError(t, err)
	}
	b := adminBackend(t, backendOpts{})

	sub, err := b.core.Subscribe(ctx, stream.Query{Clusters: []string{b.id}, GVR: podsGVR, Namespaces: []string{ns}})
	require.NoError(t, err)
	snap, next, ok := b.ev.find(sub, stream.EventSnapshot, 0)
	require.True(t, ok, "snapshot is emitted before Subscribe returns")
	require.Len(t, rowsOf(t, snap.Rows), 3)

	_, err = adminKube.CoreV1().Pods(ns).Patch(ctx, "p2", types.MergePatchType,
		[]byte(`{"metadata":{"labels":{"tier":"gold"}}}`), metav1.PatchOptions{})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		var d event.Event
		var found bool
		d, next, found = b.ev.find(sub, stream.EventDelta, next)
		if !found {
			return false
		}
		for _, r := range rowsOf(t, d.Updated) {
			if r.Name == "p2" && r.Labels["tier"] == "gold" {
				return true
			}
		}
		return false
	}, time.Second, 10*time.Millisecond, "label patch must arrive as a delta within 1s")
}

func TestEnvtestInformerStopsAfterGrace(t *testing.T) {
	ctx := context.Background()
	const ns = "grace"
	createNamespace(t, ns)
	_, err := adminKube.CoreV1().Pods(ns).Create(ctx, podSpec("p", nil), metav1.CreateOptions{})
	require.NoError(t, err)
	b := adminBackend(t, backendOpts{grace: 500 * time.Millisecond})

	sub, err := b.core.Subscribe(ctx, stream.Query{Clusters: []string{b.id}, GVR: podsGVR, Namespaces: []string{ns}})
	require.NoError(t, err)
	// Core also holds one long-lived CRD informer per connected cluster (for
	// type-cache invalidation), so Subscribe leaves two informers running:
	// the pods informer and the CRD watch.
	d, err := b.core.Debug(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, d.ActiveInformers)

	require.NoError(t, b.core.Unsubscribe(ctx, sub))
	require.Eventually(t, func() bool {
		d, err := b.core.Debug(ctx)
		return err == nil && d.Subscriptions == 0 && d.ActiveInformers == 1
	}, 2*time.Second, 25*time.Millisecond, "the pods informer must stop after the grace period, leaving only the CRD watch")
	// Shutdown releases the CRD watch too, so nothing is left running.
	b.core.Shutdown(5 * time.Second)
	d, err = b.core.Debug(ctx)
	require.NoError(t, err)
	require.Zero(t, d.ActiveInformers)
}

func TestEnvtestCRDDiscoveryRefresh(t *testing.T) {
	ctx := context.Background()
	b := adminBackend(t, backendOpts{})
	before, err := b.core.ListResourceTypes(ctx, b.id)
	require.NoError(t, err)
	widgets := resources.GVR{Group: "example.com", Version: "v1", Resource: "widgets"}
	for _, rt := range before {
		require.NotEqual(t, widgets, rt.GVR)
	}

	ext, err := apiextclient.NewForConfig(adminCfg)
	require.NoError(t, err)
	crd := &apiextv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "widgets.example.com"},
		Spec: apiextv1.CustomResourceDefinitionSpec{
			Group: "example.com",
			Scope: apiextv1.NamespaceScoped,
			Names: apiextv1.CustomResourceDefinitionNames{Plural: "widgets", Singular: "widget", Kind: "Widget", ListKind: "WidgetList"},
			Versions: []apiextv1.CustomResourceDefinitionVersion{{
				Name: "v1", Served: true, Storage: true,
				Schema: &apiextv1.CustomResourceValidation{OpenAPIV3Schema: &apiextv1.JSONSchemaProps{
					Type: "object",
					Properties: map[string]apiextv1.JSONSchemaProps{
						"spec": {Type: "object", Properties: map[string]apiextv1.JSONSchemaProps{"size": {Type: "string"}}},
					},
				}},
				AdditionalPrinterColumns: []apiextv1.CustomResourceColumnDefinition{
					{Name: "Size", Type: "string", JSONPath: ".spec.size"},
				},
			}},
		},
	}
	_, err = ext.ApiextensionsV1().CustomResourceDefinitions().Create(ctx, crd, metav1.CreateOptions{})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = ext.ApiextensionsV1().CustomResourceDefinitions().Delete(context.Background(), crd.Name, metav1.DeleteOptions{})
	})

	require.Eventually(t, func() bool {
		types, err := b.core.ListResourceTypes(ctx, b.id)
		if err != nil {
			return false
		}
		for _, rt := range types {
			if rt.GVR != widgets {
				continue
			}
			for _, c := range rt.Columns {
				if c.Name == "Size" {
					return true
				}
			}
		}
		return false
	}, 5*time.Second, 100*time.Millisecond, "new CRD with its printer column must appear within 5s")
}

var _ = corev1.Pod{}
