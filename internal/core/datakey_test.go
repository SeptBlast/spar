package core

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

const (
	oldSecretB64 = "aHVudGVyMg=="         // hunter2
	newSecretB64 = "Y29ycmVjdC1ob3JzZQ==" // correct-horse
)

func dataSecret() *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"name": "s1", "namespace": "default", "resourceVersion": "7"},
		"data":     map[string]any{"password": oldSecretB64, "user": "YWRtaW4="},
	}}
}

func secretRef(cluster string) stream.ObjectRef {
	return stream.ObjectRef{Cluster: cluster, GVR: secretGVR, Namespace: "default", Name: "s1"}
}

func (f *fixture) storedData(t *testing.T, ref stream.ObjectRef) map[string]any {
	t.Helper()
	u, err := f.clusters[ref.Cluster].dyn.Resource(ref.GVR.ToSchema()).Namespace(ref.Namespace).Get(context.Background(), ref.Name, metav1.GetOptions{})
	require.NoError(t, err)
	data, _ := u.Object["data"].(map[string]any)
	return data
}

func TestRevealSecretRefusedOnProductionAndAudited(t *testing.T) {
	f := newFixture(t, dataSecret())
	obj, err := f.core.Get(context.Background(), secretRef("prod"), GetOptions{RevealSecret: true})
	require.Nil(t, obj)
	require.Equal(t, apierr.Forbidden, codeOf(t, err))
	require.Equal(t, "secret values are hidden on production clusters", msgOf(t, err))
	for _, a := range f.clusters["prod"].dyn.Actions() {
		require.NotEqual(t, "get", a.GetVerb(), "a refused reveal must not fetch the Secret")
	}
	entries := f.audit.all()
	require.Len(t, entries, 1)
	require.Equal(t, "reveal-secret", entries[0].Verb)
	require.Equal(t, "s1", entries[0].Name)
	require.Equal(t, "error", entries[0].Result)
	require.Equal(t, "forbidden: secret values are hidden on production clusters", entries[0].Error)

	// Masked reads still work.
	obj, err = f.core.Get(context.Background(), secretRef("prod"), GetOptions{})
	require.NoError(t, err)
	require.NotContains(t, obj.YAML, oldSecretB64)
}

func TestSecretWritesRefusedOnProductionAndReadOnly(t *testing.T) {
	f := newFixture(t, dataSecret(), configMap("cm1", "default", "5"))
	ctx := context.Background()
	const yamlDoc = "apiVersion: v1\nkind: Secret\nmetadata:\n  name: s1\n  namespace: default\ndata:\n  password: " + newSecretB64 + "\n"

	for cluster, want := range map[string]string{
		"prod": "secrets cannot be edited on production clusters",
		"ro":   "cluster is read-only",
	} {
		_, err := f.core.SetDataKey(ctx, secretRef(cluster), "password", newSecretB64, "7")
		require.Equal(t, apierr.Forbidden, codeOf(t, err), cluster)
		require.Equal(t, want, msgOf(t, err))
		_, err = f.core.Apply(ctx, secretRef(cluster), yamlDoc, "7")
		require.Equal(t, apierr.Forbidden, codeOf(t, err), cluster)
		require.Equal(t, want, msgOf(t, err))
		require.Equal(t, oldSecretB64, f.storedData(t, secretRef(cluster))["password"], cluster)
	}

	ref := stream.ObjectRef{Cluster: "ro", GVR: cmGVR, Namespace: "default", Name: "cm1"}
	_, err := f.core.SetDataKey(ctx, ref, "k", "changed", "5")
	require.Equal(t, apierr.Forbidden, codeOf(t, err))
	require.Equal(t, "v", f.storedData(t, ref)["k"])

	// A production ConfigMap holds no hidden values: it stays editable.
	ref.Cluster = "prod"
	_, err = f.core.SetDataKey(ctx, ref, "k", "changed", "5")
	require.NoError(t, err)
	require.Equal(t, "changed", f.storedData(t, ref)["k"])
}

func TestSetDataKeyChangesOneKeyAndAuditsTheKeyOnly(t *testing.T) {
	f := newFixture(t, dataSecret())
	obj, err := f.core.SetDataKey(context.Background(), secretRef("dev"), "password", newSecretB64, "7")
	require.NoError(t, err)
	require.NotContains(t, obj.YAML, newSecretB64, "the reply is masked")
	require.Equal(t, map[string]any{"password": newSecretB64, "user": "YWRtaW4="}, f.storedData(t, secretRef("dev")))

	entries := f.audit.all()
	require.Len(t, entries, 1)
	require.Equal(t, "apply", entries[0].Verb)
	require.Equal(t, "secrets", entries[0].Resource)
	require.Equal(t, "s1", entries[0].Name)
	require.Equal(t, "key=password", entries[0].Detail)
	require.Equal(t, "ok", entries[0].Result)
	all := fmt.Sprintf("%+v", entries)
	require.NotContains(t, all, newSecretB64)
	require.NotContains(t, all, "correct-horse")
}

func TestSetDataKeyRefusals(t *testing.T) {
	tests := []struct {
		name, key, value, rv string
		code                 apierr.Code
	}{
		{name: "stale resourceVersion", key: "password", value: newSecretB64, rv: "6", code: apierr.Conflict},
		{name: "no resourceVersion", key: "password", value: newSecretB64, code: apierr.Invalid},
		{name: "unknown key", key: "nope", value: newSecretB64, rv: "7", code: apierr.NotFound},
		{name: "not base64", key: "password", value: "s3cr3t-plain!", rv: "7", code: apierr.Invalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, dataSecret())
			_, err := f.core.SetDataKey(context.Background(), secretRef("dev"), tt.key, tt.value, tt.rv)
			require.Equal(t, tt.code, codeOf(t, err))
			require.NotContains(t, err.Error(), tt.value)
			for _, a := range f.clusters["dev"].dyn.Actions() {
				require.NotEqual(t, "update", a.GetVerb())
			}
			entries := f.audit.all()
			require.Len(t, entries, 1)
			require.Equal(t, "error", entries[0].Result)
			require.NotContains(t, fmt.Sprintf("%+v", entries), tt.value)
		})
	}
}

// A server error on a Secret write is never passed on: it may repeat the
// value. The message does not depend on the value, however short.
func TestSetDataKeyServerErrorIsFixedPerCode(t *testing.T) {
	gr := schema.GroupResource{Resource: "secrets"}
	for _, tt := range []struct {
		name, value, message string
		code                 apierr.Code
		server               error
	}{
		{"webhook echo", newSecretB64, "the API server forbade the change; check your permissions and admission policies",
			apierr.Forbidden, apierrors.NewForbidden(gr, "s1", errors.New("webhook rejected correct-horse"))},
		{"short value", "YQ==", "the API server forbade the change; check your permissions and admission policies",
			apierr.Forbidden, apierrors.NewForbidden(gr, "s1", errors.New("User cannot update"))},
		{"changed between get and update", newSecretB64, "the object changed on the server since it was loaded",
			apierr.Conflict, apierrors.NewConflict(gr, "s1", errors.New("correct-horse is stale"))},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, dataSecret())
			f.clusters["dev"].dyn.PrependReactor("update", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, tt.server
			})
			_, err := f.core.SetDataKey(context.Background(), secretRef("dev"), "password", tt.value, "7")
			require.Equal(t, tt.code, codeOf(t, err))
			require.Equal(t, tt.message, msgOf(t, err))
			require.NotContains(t, fmt.Sprintf("%+v", f.audit.all()), "correct-horse")
		})
	}
}

func TestSetDataKeyOnlyForConfigMapsAndSecrets(t *testing.T) {
	f := newFixture(t)
	ref := stream.ObjectRef{Cluster: "dev", GVR: resources.GVR{Group: "apps", Version: "v1", Resource: "deployments"}, Namespace: "default", Name: "web"}
	_, err := f.core.SetDataKey(context.Background(), ref, "k", "v", "1")
	require.Equal(t, apierr.Invalid, codeOf(t, err))
	require.Empty(t, f.clusters["dev"].dyn.Actions())
}

// A cluster tagged production while the reveal is being fetched gets nothing.
func TestRevealSecretRefusedWhenTaggedDuringFetch(t *testing.T) {
	f := newFixture(t, dataSecret())
	f.clusters["dev"].dyn.PrependReactor("get", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
		assert.NoError(t, f.core.SetClusterTags(context.Background(), "dev", config.ClusterTags{Production: true}))
		return false, nil, nil
	})
	obj, err := f.core.Get(context.Background(), secretRef("dev"), GetOptions{RevealSecret: true})
	require.Nil(t, obj)
	require.Equal(t, apierr.Forbidden, codeOf(t, err))
}
