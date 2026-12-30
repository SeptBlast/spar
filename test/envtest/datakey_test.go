//go:build envtest

package envtest

import (
	"context"
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/core"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

func TestEnvtestSetDataKey(t *testing.T) {
	ctx := context.Background()
	ns := createNamespace(t, "datakey")
	_, err := adminKube.CoreV1().Secrets(ns).Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "s"},
		Data:       map[string][]byte{"password": []byte("hunter2"), "user": []byte("admin")},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	b := adminBackend(t, backendOpts{})
	ref := stream.ObjectRef{Cluster: b.id, GVR: resources.GVR{Version: "v1", Resource: "secrets"}, Namespace: ns, Name: "s"}

	loaded, err := b.core.Get(ctx, ref, core.GetOptions{RevealSecret: true})
	require.NoError(t, err)

	// "correct-horse", binary-safe through the API server.
	saved, err := b.core.SetDataKey(ctx, ref, "password", "Y29ycmVjdC1ob3JzZQ==", loaded.ResourceVersion)
	require.NoError(t, err)
	require.NotEqual(t, loaded.ResourceVersion, saved.ResourceVersion)
	live, err := adminKube.CoreV1().Secrets(ns).Get(ctx, "s", metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, map[string][]byte{"password": []byte("correct-horse"), "user": []byte("admin")}, live.Data)

	// Saving again with the version from before the change overwrites nothing.
	_, err = b.core.SetDataKey(ctx, ref, "password", "bG9zdA==", loaded.ResourceVersion)
	require.Equal(t, apierr.Conflict, codeOf(t, err))
	after, err := adminKube.CoreV1().Secrets(ns).Get(ctx, "s", metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, live.ResourceVersion, after.ResourceVersion)
	require.Equal(t, []byte("correct-horse"), after.Data["password"])

	_, err = adminKube.CoreV1().ConfigMaps(ns).Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "cm"},
		Data:       map[string]string{"k": "v1"},
		BinaryData: map[string][]byte{"bin": {0xff, 0x00}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	cmRef := stream.ObjectRef{Cluster: b.id, GVR: cmGVR, Namespace: ns, Name: "cm"}
	obj, err := b.core.Get(ctx, cmRef, core.GetOptions{})
	require.NoError(t, err)
	_, err = b.core.SetDataKey(ctx, cmRef, "k", "line 1\nline 2\n", obj.ResourceVersion)
	require.NoError(t, err)
	cm, err := adminKube.CoreV1().ConfigMaps(ns).Get(ctx, "cm", metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"k": "line 1\nline 2\n"}, cm.Data)
	require.Equal(t, map[string][]byte{"bin": {0xff, 0x00}}, cm.BinaryData)
}

// client-go joins a resource type into the URL and resolves "..", so these
// refs would read Secrets past the checks made on them.
func TestEnvtestCraftedRefsAreRefused(t *testing.T) {
	ctx := context.Background()
	ns := createNamespace(t, "crafted")
	_, err := adminKube.CoreV1().Secrets(ns).Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "s"}, Data: map[string][]byte{"password": []byte("hunter2")},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	b := adminBackend(t, backendOpts{tags: config.ClusterTags{Production: true}})

	for name, ref := range map[string]stream.ObjectRef{
		"resource":       {GVR: resources.GVR{Version: "v1", Resource: "configmaps/../secrets"}, Namespace: ns, Name: "s"},
		"group":          {GVR: resources.GVR{Group: "../api", Version: "v1", Resource: "secrets"}, Namespace: ns, Name: "s"},
		"version":        {GVR: resources.GVR{Group: "apps", Version: "../../api/v1", Resource: "secrets"}, Namespace: ns, Name: "s"},
		"empty resource": {GVR: resources.GVR{Version: "v1"}, Namespace: ns, Name: "secrets"},
	} {
		t.Run(name, func(t *testing.T) {
			ref.Cluster = b.id
			for _, reveal := range []bool{false, true} {
				obj, err := b.core.Get(ctx, ref, core.GetOptions{RevealSecret: reveal})
				require.Nil(t, obj)
				require.Equal(t, apierr.Invalid, codeOf(t, err))
			}
			_, err := b.core.Events(ctx, ref)
			require.Equal(t, apierr.Invalid, codeOf(t, err))
			_, err = b.core.SubscribeObject(ctx, ref)
			require.Equal(t, apierr.Invalid, codeOf(t, err))
			_, err = b.core.Subscribe(ctx, stream.Query{Clusters: []string{b.id}, GVR: ref.GVR})
			require.Equal(t, apierr.Invalid, codeOf(t, err))
			_, err = b.core.Apply(ctx, ref, "kind: Secret", "1")
			require.Equal(t, apierr.Invalid, codeOf(t, err))
			err = b.core.Delete(ctx, ref, core.DeleteOptions{Confirm: ref.Name})
			require.Equal(t, apierr.Invalid, codeOf(t, err))
			res, err := b.core.DeleteMany(ctx, []stream.ObjectRef{ref}, core.DeleteOptions{Confirm: "delete 1"})
			require.NoError(t, err)
			require.NotNil(t, res[0].Error)
			require.Equal(t, apierr.Invalid, res[0].Error.Code)
		})
	}
	_, err = adminKube.CoreV1().Secrets(ns).Get(ctx, "s", metav1.GetOptions{})
	require.NoError(t, err)
}

// The API server refuses these; Spar reports it without the server's text.
func TestEnvtestSetDataKeyRefusedByServer(t *testing.T) {
	ctx := context.Background()
	ns := createNamespace(t, "datakey-refused")
	immutable := true
	for name, frozen := range map[string]*bool{"frozen": &immutable, "plain": nil} {
		_, err := adminKube.CoreV1().Secrets(ns).Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: name}, Immutable: frozen, Data: map[string][]byte{"k": []byte("v")},
		}, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	b := adminBackend(t, backendOpts{})

	for name, value := range map[string]string{
		"frozen": "bmV3",
		// Over the 1 MiB limit of a Secret.
		"plain": base64.StdEncoding.EncodeToString(make([]byte, 1<<20+1)),
	} {
		ref := stream.ObjectRef{Cluster: b.id, GVR: resources.GVR{Version: "v1", Resource: "secrets"}, Namespace: ns, Name: name}
		obj, err := b.core.Get(ctx, ref, core.GetOptions{})
		require.NoError(t, err)
		_, err = b.core.SetDataKey(ctx, ref, "k", value, obj.ResourceVersion)
		require.Equal(t, apierr.Invalid, codeOf(t, err), name)
		require.ErrorContains(t, err, "rejected the change as invalid", name)
		live, err := adminKube.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
		require.NoError(t, err)
		require.Equal(t, []byte("v"), live.Data["k"], name)
	}
}
