//go:build envtest

package envtest

import (
	"context"
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/core"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

func codeOf(t testing.TB, err error) apierr.Code {
	t.Helper()
	var ae *apierr.Error
	require.True(t, errors.As(err, &ae), "not an apierr: %v", err)
	return ae.Code
}

var cmGVR = resources.GVR{Version: "v1", Resource: "configmaps"}

func TestEnvtestApplyConflict(t *testing.T) {
	ctx := context.Background()
	const ns = "conflict"
	createNamespace(t, ns)
	_, err := adminKube.CoreV1().ConfigMaps(ns).Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "cm"}, Data: map[string]string{"k": "v1"},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	b := adminBackend(t, backendOpts{})
	ref := stream.ObjectRef{Cluster: b.id, GVR: cmGVR, Namespace: ns, Name: "cm"}

	obj, err := b.core.Get(ctx, ref, core.GetOptions{})
	require.NoError(t, err)
	require.NotEmpty(t, obj.ResourceVersion)

	// Out-of-band change bumps the resourceVersion.
	live, err := adminKube.CoreV1().ConfigMaps(ns).Get(ctx, "cm", metav1.GetOptions{})
	require.NoError(t, err)
	live.Data["k"] = "v2"
	_, err = adminKube.CoreV1().ConfigMaps(ns).Update(ctx, live, metav1.UpdateOptions{})
	require.NoError(t, err)

	_, err = b.core.Apply(ctx, ref, obj.YAML, obj.ResourceVersion)
	require.Error(t, err)
	require.Equal(t, apierr.Conflict, codeOf(t, err))

	// A fresh Get applies cleanly.
	fresh, err := b.core.Get(ctx, ref, core.GetOptions{})
	require.NoError(t, err)
	_, err = b.core.Apply(ctx, ref, fresh.YAML, fresh.ResourceVersion)
	require.NoError(t, err)
}

func TestEnvtestReadOnlyRejectsDelete(t *testing.T) {
	ctx := context.Background()
	const ns = "readonly"
	createNamespace(t, ns)
	_, err := adminKube.CoreV1().Pods(ns).Create(ctx, podSpec("keep", nil), metav1.CreateOptions{})
	require.NoError(t, err)
	b := adminBackend(t, backendOpts{tags: config.ClusterTags{ReadOnly: true}})

	ref := stream.ObjectRef{Cluster: b.id, GVR: podsGVR, Namespace: ns, Name: "keep"}
	err = b.core.Delete(ctx, ref, core.DeleteOptions{})
	require.Equal(t, apierr.Forbidden, codeOf(t, err))

	_, err = adminKube.CoreV1().Pods(ns).Get(ctx, "keep", metav1.GetOptions{})
	require.NoError(t, err, "the pod must still exist")
}
