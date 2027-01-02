package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	fakedisc "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"
	metadatafake "k8s.io/client-go/metadata/fake"
	"k8s.io/client-go/openapi"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/cache"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

var (
	cmGVR     = resources.GVR{Version: "v1", Resource: "configmaps"}
	secretGVR = resources.GVR{Version: "v1", Resource: "secrets"}
	podGVR    = resources.GVR{Version: "v1", Resource: "pods"}
	widgetGVR = resources.GVR{Group: "example.com", Version: "v1", Resource: "widgets"}
)

// memAudit is an in-memory audit.Logger.
type memAudit struct {
	mu      sync.Mutex
	entries []audit.Entry
	fail    error
}

func (m *memAudit) Record(e audit.Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries = append(m.entries, e)
	return m.fail
}

func (m *memAudit) reset() {
	m.mu.Lock()
	m.entries = nil
	m.mu.Unlock()
}

func (m *memAudit) all() []audit.Entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]audit.Entry(nil), m.entries...)
}

// confirmer stands in for the native dialog: it approves unless deny is set
// and records what it was asked.
type confirmer struct {
	mu    sync.Mutex
	deny  bool
	asked []string
	// during, when set, runs while the "dialog" is open.
	during func()
}

func (c *confirmer) confirm(title, message string) bool {
	c.mu.Lock()
	c.asked = append(c.asked, title+"\n"+message)
	deny, during := c.deny, c.during
	c.mu.Unlock()
	if during != nil {
		during()
	}
	return !deny
}

func (c *confirmer) messages() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.asked...)
}

// events records every emitted event.
type events struct {
	mu  sync.Mutex
	evs []event.Event
}

func (e *events) emit(ev event.Event) {
	e.mu.Lock()
	e.evs = append(e.evs, ev)
	e.mu.Unlock()
}

func (e *events) find(pred func(event.Event) bool) (event.Event, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, ev := range e.evs {
		if pred(ev) {
			return ev, true
		}
	}
	return event.Event{}, false
}

// stubDiscovery serves fixed resource lists and counts calls.
type stubDiscovery struct {
	*fakedisc.FakeDiscovery
	mu    sync.Mutex
	lists []*metav1.APIResourceList
	// older are served, but are not the preferred version of their group.
	older []*metav1.APIResourceList
	calls atomic.Int64
	// gvCalls counts ServerResourcesForGroupVersion; gvErr, when set, is
	// returned by it.
	gvCalls atomic.Int64
	gvErr   error
	oapi    openapi.Client
}

func (s *stubDiscovery) ServerPreferredResources() ([]*metav1.APIResourceList, error) {
	s.calls.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lists, nil
}

// ServerResourcesForGroupVersion serves one list from lists, or a 404 like
// the real discovery client for a group version that is not served.
func (s *stubDiscovery) ServerResourcesForGroupVersion(gv string) (*metav1.APIResourceList, error) {
	s.gvCalls.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gvErr != nil {
		return nil, s.gvErr
	}
	for _, l := range slices.Concat(s.lists, s.older) {
		if l.GroupVersion == gv {
			return l, nil
		}
	}
	return nil, apierrors.NewNotFound(schema.GroupResource{}, gv)
}

func (s *stubDiscovery) add(l *metav1.APIResourceList) {
	s.mu.Lock()
	s.lists = append(s.lists, l)
	s.mu.Unlock()
}

func (s *stubDiscovery) OpenAPIV3() openapi.Client { return s.oapi }

// kubeWithDiscovery swaps the fake clientset's discovery for a stub.
type kubeWithDiscovery struct {
	*kubefake.Clientset
	disc *stubDiscovery
}

func (k *kubeWithDiscovery) Discovery() discovery.DiscoveryInterfaces { return k.disc }

type fakeCluster struct {
	dyn  *dynamicfake.FakeDynamicClient
	kube *kubefake.Clientset
	disc *stubDiscovery
	conn *cluster.Conn
}

var lw = []string{"get", "list", "watch", "update", "delete"}

func newFakeCluster(t *testing.T, id string, objs ...runtime.Object) *fakeCluster {
	t.Helper()
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{
			cmGVR.ToSchema():             "ConfigMapList",
			secretGVR.ToSchema():         "SecretList",
			podGVR.ToSchema():            "PodList",
			crdGVR.ToSchema():            "CustomResourceDefinitionList",
			widgetGVR.ToSchema():         "WidgetList",
			podMetricsGVR:                "PodMetricsList",
			nodeMetricsGVR:               "NodeMetricsList",
			servicesGVR.ToSchema():       "ServiceList",
			endpointSlicesGVR.ToSchema(): "EndpointSliceList",
			hpasGVR.ToSchema():           "HorizontalPodAutoscalerList",
			pdbsGVR.ToSchema():           "PodDisruptionBudgetList",
			netpolsGVR.ToSchema():        "NetworkPolicyList",
			replicaSetsGVR.ToSchema():    "ReplicaSetList",
		}, objs...)
	kube := kubefake.NewClientset()
	kube.PrependReactor("create", "selfsubjectaccessreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		r := a.(k8stesting.CreateAction).GetObject().(*authv1.SelfSubjectAccessReview)
		r.Status.Allowed = true
		return true, r, nil
	})
	disc := &stubDiscovery{FakeDiscovery: &fakedisc.FakeDiscovery{}, lists: []*metav1.APIResourceList{
		{GroupVersion: "v1", APIResources: []metav1.APIResource{
			{Name: "configmaps", Kind: "ConfigMap", Namespaced: true, Verbs: lw},
			{Name: "secrets", Kind: "Secret", Namespaced: true, Verbs: lw},
			{Name: "pods", Kind: "Pod", Namespaced: true, Verbs: lw},
		}},
		{GroupVersion: "apiextensions.k8s.io/v1", APIResources: []metav1.APIResource{
			{Name: "customresourcedefinitions", Kind: "CustomResourceDefinition", Verbs: lw},
		}},
	}}
	scheme := metadatafake.NewTestScheme()
	require.NoError(t, metav1.AddMetaToScheme(scheme))
	var metaObjs []runtime.Object
	for _, o := range objs {
		if u, ok := o.(*unstructured.Unstructured); ok {
			metaObjs = append(metaObjs, &metav1.PartialObjectMetadata{
				TypeMeta:   metav1.TypeMeta{APIVersion: u.GetAPIVersion(), Kind: u.GetKind()},
				ObjectMeta: metav1.ObjectMeta{Name: u.GetName(), Namespace: u.GetNamespace(), UID: u.GetUID(), ResourceVersion: u.GetResourceVersion()},
			})
		}
	}
	meta := metadatafake.NewSimpleMetadataClient(scheme, metaObjs...)
	return &fakeCluster{
		dyn: dyn, kube: kube, disc: disc,
		conn: &cluster.Conn{ID: id, REST: &rest.Config{Host: "https://" + id}, Dynamic: dyn,
			Kube: &kubeWithDiscovery{Clientset: kube, disc: disc}, Metadata: meta},
	}
}

type fixture struct {
	dials    atomic.Int64 // Connector calls
	confirms *confirmer
	core     *Core
	audit    *memAudit
	events   *events
	clusters map[string]*fakeCluster
	dir      string
}

// newFixture builds a Core over three contexts: dev (untagged), prod
// (Production) and ro (ReadOnly), each with its own fake clients.
func newFixture(t *testing.T, objs ...runtime.Object) *fixture {
	t.Helper()
	return newFixtureWith(t, true, objs...)
}

// newFixtureWith is newFixture; connect=false leaves every cluster
// Disconnected.
func newFixtureWith(t *testing.T, connect bool, objs ...runtime.Object) *fixture {
	t.Helper()
	dir := t.TempDir()
	kc := filepath.Join(dir, "kubeconfig")
	var b strings.Builder
	b.WriteString("apiVersion: v1\nkind: Config\nclusters:\n")
	for _, n := range []string{"dev", "prod", "ro"} {
		fmt.Fprintf(&b, "- name: %[1]s\n  cluster: {server: https://%[1]s}\n", n)
	}
	b.WriteString("users:\n- name: u\n  user: {token: abc}\ncontexts:\n")
	for _, n := range []string{"dev", "prod", "ro"} {
		fmt.Fprintf(&b, "- name: %[1]s\n  context: {cluster: %[1]s, user: u}\n", n)
	}
	require.NoError(t, os.WriteFile(kc, []byte(b.String()), 0o600))

	f := &fixture{confirms: &confirmer{}, audit: &memAudit{}, events: &events{}, clusters: map[string]*fakeCluster{}, dir: dir}
	for _, n := range []string{"dev", "prod", "ro"} {
		var copies []runtime.Object
		for _, o := range objs {
			copies = append(copies, o.DeepCopyObject())
		}
		f.clusters[n] = newFakeCluster(t, n, copies...)
	}
	cfg := &config.Config{Clusters: map[string]config.ClusterTags{
		"prod": {Production: true},
		"ro":   {ReadOnly: true},
	}}
	mgr := cluster.NewManager(cfg, []string{kc}, f.events.emit, cluster.ManagerOptions{
		Connector: func(c cluster.Context) (*cluster.Conn, error) {
			f.dials.Add(1)
			fc, ok := f.clusters[c.Name]
			if !ok {
				return nil, errors.New("no such fake cluster")
			}
			// A new *Conn per dial, as in production, so the stale-Conn
			// guards are exercised across reconnects.
			cp := *fc.conn
			return &cp, nil
		},
	})
	cm := cache.NewManager(func(id string) (*cluster.Conn, bool) { return mgr.Get(id) }, cache.Options{
		OnAuthError: func(id string, conn *cluster.Conn, err error) { mgr.MarkAuthExpired(id, conn, err.Error()) },
	})
	f.core = New(Deps{
		Config:    cfg,
		ConfigDir: dir,
		Clusters:  mgr,
		Cache:     cm,
		Sessions:  ops.NewRegistry(f.events.emit),
		Audit:     f.audit,
		Emit:      f.events.emit,
	})
	t.Cleanup(func() { f.core.Shutdown(5 * time.Second) })
	f.core.confirmFn = f.confirms.confirm
	if connect {
		for _, n := range []string{"dev", "prod", "ro"} {
			require.NoError(t, f.core.ConnectCluster(context.Background(), n))
		}
	}
	f.audit.reset()
	return f
}

func codeOf(t *testing.T, err error) apierr.Code {
	t.Helper()
	var ae *apierr.Error
	require.True(t, errors.As(err, &ae), "not an apierr: %v", err)
	return ae.Code
}

func msgOf(t *testing.T, err error) string {
	t.Helper()
	var ae *apierr.Error
	require.True(t, errors.As(err, &ae), "not an apierr: %v", err)
	return ae.Message
}

func configMap(name, ns, rv string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": map[string]any{
			"name": name, "namespace": ns, "resourceVersion": rv, "uid": "uid-" + name,
			"managedFields": []any{map[string]any{"manager": "kubectl"}},
		},
		"data": map[string]any{"k": "v"},
	}}
}

func crd(group, kind, plural, column string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apiextensions.k8s.io/v1",
		"kind":       "CustomResourceDefinition",
		"metadata":   map[string]any{"name": plural + "." + group, "uid": "crd-" + plural},
		"spec": map[string]any{
			"group": group,
			"names": map[string]any{"kind": kind, "plural": plural},
			"scope": "Namespaced",
			"versions": []any{map[string]any{
				"name": "v1", "served": true, "storage": true,
				"additionalPrinterColumns": []any{
					map[string]any{"name": column, "type": "string", "jsonPath": ".spec." + strings.ToLower(column)},
				},
			}},
		},
	}}
}

var widgetList = &metav1.APIResourceList{GroupVersion: "example.com/v1", APIResources: []metav1.APIResource{
	{Name: "widgets", Kind: "Widget", Namespaced: true, Verbs: lw},
}}

const cmYAML = `apiVersion: v1
kind: ConfigMap
metadata:
  name: cm1
  namespace: default
data:
  k: changed
`

func TestApplyReadOnlyForbiddenAndAudited(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "5"))
	ref := stream.ObjectRef{Cluster: "ro", GVR: cmGVR, Namespace: "default", Name: "cm1"}

	_, err := f.core.Apply(context.Background(), ref, cmYAML, "5")
	require.Error(t, err)
	require.Equal(t, apierr.Forbidden, codeOf(t, err))
	require.Equal(t, "cluster is read-only", msgOf(t, err))

	for _, a := range f.clusters["ro"].dyn.Actions() {
		require.NotEqual(t, "update", a.GetVerb(), "read-only cluster must not be written")
	}
	err = f.core.Delete(context.Background(), ref, DeleteOptions{Confirm: "cm1"})
	require.Equal(t, apierr.Forbidden, codeOf(t, err))

	entries := f.audit.all()
	require.Len(t, entries, 2)
	e := entries[0]
	require.Equal(t, "apply", e.Verb)
	require.Equal(t, "ro", e.Cluster)
	require.Equal(t, "configmaps", e.Resource)
	require.Equal(t, "v1", e.Version)
	require.Equal(t, "default", e.Namespace)
	require.Equal(t, "cm1", e.Name)
	require.Equal(t, "error", e.Result)
	require.Contains(t, e.Error, "read-only")
	require.NotEmpty(t, e.User)
	require.False(t, e.TS.IsZero())
	require.Equal(t, "delete", entries[1].Verb)
}

func TestDeleteProductionRequiresConfirm(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "5"))
	ctx := context.Background()
	ref := stream.ObjectRef{Cluster: "prod", GVR: cmGVR, Namespace: "default", Name: "cm1"}

	err := f.core.Delete(ctx, ref, DeleteOptions{Confirm: "cm"})
	require.Equal(t, apierr.Invalid, codeOf(t, err))
	require.Equal(t, "type the object name to confirm", msgOf(t, err))
	_, gerr := f.clusters["prod"].dyn.Resource(cmGVR.ToSchema()).Namespace("default").Get(ctx, "cm1", metav1.GetOptions{})
	require.NoError(t, gerr, "object must survive an unconfirmed delete")

	require.NoError(t, f.core.Delete(ctx, ref, DeleteOptions{Confirm: "cm1"}))
	_, gerr = f.clusters["prod"].dyn.Resource(cmGVR.ToSchema()).Namespace("default").Get(ctx, "cm1", metav1.GetOptions{})
	require.True(t, apierrors.IsNotFound(gerr))

	// Non-production clusters need no confirmation.
	devRef := ref
	devRef.Cluster = "dev"
	require.NoError(t, f.core.Delete(ctx, devRef, DeleteOptions{}))

	entries := f.audit.all()
	require.Len(t, entries, 3)
	require.Equal(t, "error", entries[0].Result)
	require.Contains(t, entries[0].Error, "confirm")
	require.Equal(t, "ok", entries[1].Result)
	require.Empty(t, entries[1].Error)
	require.Equal(t, "ok", entries[2].Result)
}

func TestApplyRejectsKindMismatch(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "5"))
	ctx := context.Background()
	ref := stream.ObjectRef{Cluster: "dev", GVR: cmGVR, Namespace: "default", Name: "cm1"}

	for name, y := range map[string]string{
		"kind":      strings.Replace(cmYAML, "kind: ConfigMap", "kind: Secret", 1),
		"name":      strings.Replace(cmYAML, "name: cm1", "name: other", 1),
		"namespace": strings.Replace(cmYAML, "namespace: default", "namespace: kube-system", 1),
		"group":     strings.Replace(cmYAML, "apiVersion: v1", "apiVersion: apps/v1", 1),
		"garbage":   "::: not yaml",
	} {
		_, err := f.core.Apply(ctx, ref, y, "5")
		require.Error(t, err, name)
		require.Equal(t, apierr.Invalid, codeOf(t, err), name)
	}
	for _, a := range f.clusters["dev"].dyn.Actions() {
		require.NotEqual(t, "update", a.GetVerb())
	}

	obj, err := f.core.Apply(ctx, ref, cmYAML, "5")
	require.NoError(t, err)
	require.Equal(t, "ConfigMap", obj.Kind)
	require.Contains(t, obj.YAML, "k: changed")
	var updated *unstructured.Unstructured
	for _, a := range f.clusters["dev"].dyn.Actions() {
		if a.GetVerb() == "update" {
			updated = a.(k8stesting.UpdateAction).GetObject().(*unstructured.Unstructured)
		}
	}
	require.NotNil(t, updated)
	require.Equal(t, "5", updated.GetResourceVersion())
	entries := f.audit.all()
	require.Equal(t, "ok", entries[len(entries)-1].Result)
}

func TestApplyConflict(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "5"))
	f.clusters["dev"].dyn.PrependReactor("update", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "configmaps"}, "cm1", errors.New("stale"))
	})
	ref := stream.ObjectRef{Cluster: "dev", GVR: cmGVR, Namespace: "default", Name: "cm1"}
	_, err := f.core.Apply(context.Background(), ref, cmYAML, "4")
	require.Equal(t, apierr.Conflict, codeOf(t, err))
	entries := f.audit.all()
	require.Len(t, entries, 1)
	require.Equal(t, "error", entries[0].Result)
	require.NotEmpty(t, entries[0].Error)
}

func TestAuditFailureDoesNotFailMutation(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "5"))
	f.audit.fail = errors.New("disk full")
	ref := stream.ObjectRef{Cluster: "dev", GVR: cmGVR, Namespace: "default", Name: "cm1"}
	_, err := f.core.Apply(context.Background(), ref, cmYAML, "5")
	require.NoError(t, err)
}

func TestGetMasksSecretUnlessRevealed(t *testing.T) {
	secret := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Secret",
		"metadata": map[string]any{
			"name": "s1", "namespace": "default", "resourceVersion": "7",
			"managedFields": []any{map[string]any{"manager": "kubectl"}},
			"annotations": map[string]any{
				lastApplied: `{"data":{"password":"aHVudGVyMg=="},"stringData":{"token":"plain-token"}}`,
				"keep":      "me",
			},
		},
		"data":       map[string]any{"password": "aHVudGVyMg=="},
		"stringData": map[string]any{"token": "plain-token"},
	}}
	f := newFixture(t, secret, configMap("cm1", "default", "3"))
	ctx := context.Background()
	ref := stream.ObjectRef{Cluster: "dev", GVR: secretGVR, Namespace: "default", Name: "s1"}

	obj, err := f.core.Get(ctx, ref, GetOptions{})
	require.NoError(t, err)
	require.Equal(t, "Secret", obj.Kind)
	require.Equal(t, "7", obj.ResourceVersion)
	require.Equal(t, ref, obj.Ref)
	require.NotContains(t, obj.YAML, "aHVudGVyMg==")
	require.NotContains(t, obj.YAML, "plain-token")
	require.Contains(t, obj.YAML, "password: '***'")
	require.Contains(t, obj.YAML, "token: '***'")
	require.NotContains(t, obj.YAML, "managedFields")
	require.NotContains(t, obj.YAML, lastApplied)
	require.Contains(t, obj.YAML, "keep: me")

	obj, err = f.core.Get(ctx, ref, GetOptions{RevealSecret: true})
	require.NoError(t, err)
	require.Contains(t, obj.YAML, "aHVudGVyMg==")
	require.Contains(t, obj.YAML, "plain-token")
	require.Contains(t, obj.YAML, lastApplied)
	require.NotContains(t, obj.YAML, "managedFields")

	// Non-secrets are never masked.
	obj, err = f.core.Get(ctx, stream.ObjectRef{Cluster: "dev", GVR: cmGVR, Namespace: "default", Name: "cm1"}, GetOptions{})
	require.NoError(t, err)
	require.Contains(t, obj.YAML, "k: v")
	require.NotContains(t, obj.YAML, "managedFields")

	_, err = f.core.Get(ctx, stream.ObjectRef{Cluster: "dev", GVR: cmGVR, Namespace: "default", Name: "nope"}, GetOptions{})
	require.Equal(t, apierr.NotFound, codeOf(t, err))
}

const lastApplied = "kubectl.kubernetes.io/last-applied-configuration"

func TestGetDropsEmptyAnnotationsOnMaskedSecret(t *testing.T) {
	secret := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{
			"name": "s2", "namespace": "default", "resourceVersion": "1",
			"annotations": map[string]any{lastApplied: `{"stringData":{"token":"plain-token"}}`},
		},
		"data": map[string]any{"a": "Yg=="},
	}}
	f := newFixture(t, secret)
	ref := stream.ObjectRef{Cluster: "dev", GVR: secretGVR, Namespace: "default", Name: "s2"}
	obj, err := f.core.Get(context.Background(), ref, GetOptions{})
	require.NoError(t, err)
	require.NotContains(t, obj.YAML, "annotations")
	require.NotContains(t, obj.YAML, "plain-token")
}

const secretYAML = `apiVersion: v1
kind: Secret
metadata:
  name: s1
  namespace: default
  annotations:
    kubectl.kubernetes.io/last-applied-configuration: '{"stringData":{"token":"plain-token"}}'
stringData:
  token: plain-token
`

func secretFixture(t *testing.T) (*fixture, stream.ObjectRef) {
	secret := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"name": "s1", "namespace": "default", "resourceVersion": "7", "uid": "sec-uid"},
		"data":     map[string]any{"token": "cGxhaW4="},
	}}
	return newFixture(t, secret), stream.ObjectRef{Cluster: "dev", GVR: secretGVR, Namespace: "default", Name: "s1"}
}

func TestApplySecretResultIsMasked(t *testing.T) {
	f, ref := secretFixture(t)
	obj, err := f.core.Apply(context.Background(), ref, secretYAML, "7")
	require.NoError(t, err)
	require.NotContains(t, obj.YAML, "plain-token")
	require.NotContains(t, obj.YAML, lastApplied)
	require.Contains(t, obj.YAML, "token: '***'")
}

func TestApplyRejectsMaskedSecretValues(t *testing.T) {
	f, ref := secretFixture(t)
	head := "apiVersion: v1\nkind: Secret\nmetadata:\n  name: s1\n  namespace: default\n"
	for field, y := range map[string]string{
		"data":       head + "data:\n  token: '***'\n",
		"stringData": head + "stringData:\n  token: '***'\n",
	} {
		_, err := f.core.Apply(context.Background(), ref, y, "7")
		require.Equal(t, apierr.Invalid, codeOf(t, err), field)
		require.Equal(t, "secret values are masked; reveal the secret before editing", msgOf(t, err), field)
	}
	for _, a := range f.clusters["dev"].dyn.Actions() {
		require.NotEqual(t, "update", a.GetVerb())
	}
}

func TestApplyRequiresResourceVersion(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "5"))
	ref := stream.ObjectRef{Cluster: "dev", GVR: cmGVR, Namespace: "default", Name: "cm1"}
	_, err := f.core.Apply(context.Background(), ref, cmYAML, "")
	require.Equal(t, apierr.Invalid, codeOf(t, err))
	require.Equal(t, "resourceVersion is required", msgOf(t, err))
	require.Empty(t, f.clusters["dev"].dyn.Actions(), "no API call before validation")
}

func TestOpenExecReadOnlyForbiddenAndAudited(t *testing.T) {
	f := newFixture(t)
	called := false
	f.core.execFn = func(context.Context, *rest.Config, kubernetes.Interface, ops.ExecRequest, *ops.Session, func([]byte)) error {
		called = true
		return nil
	}
	id, err := f.core.OpenExec(context.Background(), ops.ExecRequest{Cluster: "ro", Namespace: "default", Pod: "p1"})
	require.Empty(t, id)
	require.Equal(t, apierr.Forbidden, codeOf(t, err))
	require.Equal(t, "cluster is read-only", msgOf(t, err))
	require.False(t, called)
	entries := f.audit.all()
	require.Len(t, entries, 1)
	require.Equal(t, "exec", entries[0].Verb)
	require.Equal(t, "ro", entries[0].Cluster)
	require.Equal(t, "error", entries[0].Result)
}

func TestEventsDoesNotLoadSecretValues(t *testing.T) {
	f, ref := secretFixture(t)
	var selector string
	f.clusters["dev"].kube.PrependReactor("list", "events", func(a k8stesting.Action) (bool, runtime.Object, error) {
		selector = a.(k8stesting.ListAction).GetListRestrictions().Fields.String()
		return false, nil, nil
	})
	_, err := f.core.Events(context.Background(), ref)
	require.NoError(t, err)
	require.Equal(t, "involvedObject.uid=sec-uid", selector)
	for _, a := range f.clusters["dev"].dyn.Actions() {
		require.NotEqual(t, "get", a.GetVerb(), "Events must not fetch the full object")
	}
}

func TestSetClusterTagsRaceWithManager(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 25 {
				assert.NoError(t, f.core.SetClusterTags(ctx, "dev", config.ClusterTags{Production: (i+j)%2 == 0}))
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 100 {
			_, _ = f.core.ListClusters(ctx)
			_ = f.core.clusters.List() // the Connect/retry/Reload paths read tags like this
			f.core.clusters.MarkDegraded("dev", "x")
			_ = f.core.ConnectCluster(ctx, "prod")
			f.core.clusters.Reload()
			_ = f.core.tags("dev")
		}
	}()
	wg.Wait()
}

func TestEventsSortedNewestFirst(t *testing.T) {
	pod := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "p1", "namespace": "default", "uid": "pod-uid"},
	}}
	f := newFixture(t, pod)
	ctx := context.Background()
	base := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	mk := func(name string, last time.Time, micro bool) *corev1.Event {
		ev := &corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: name, Namespace: "default"},
			InvolvedObject: corev1.ObjectReference{UID: "pod-uid", Kind: "Pod", Name: "p1"},
			Type:           "Normal", Reason: "R-" + name, Message: "m-" + name, Count: 2,
			Source: corev1.EventSource{Component: "kubelet"},
		}
		if micro {
			ev.EventTime = metav1.NewMicroTime(last)
			ev.ReportingController = "ctrl"
			ev.Source = corev1.EventSource{}
		} else {
			ev.LastTimestamp = metav1.NewTime(last)
		}
		return ev
	}
	kube := f.clusters["dev"].kube
	for _, ev := range []*corev1.Event{
		mk("old", base, false),
		mk("newest", base.Add(3*time.Hour), true),
		mk("mid", base.Add(time.Hour), false),
	} {
		_, err := kube.CoreV1().Events("default").Create(ctx, ev, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	var selector string
	kube.PrependReactor("list", "events", func(a k8stesting.Action) (bool, runtime.Object, error) {
		selector = a.(k8stesting.ListAction).GetListRestrictions().Fields.String()
		return false, nil, nil
	})

	items, err := f.core.Events(ctx, stream.ObjectRef{Cluster: "dev", GVR: podGVR, Namespace: "default", Name: "p1"})
	require.NoError(t, err)
	require.Equal(t, "involvedObject.uid=pod-uid", selector)
	require.Len(t, items, 3)
	require.Equal(t, []string{"R-newest", "R-mid", "R-old"}, []string{items[0].Reason, items[1].Reason, items[2].Reason})
	require.Equal(t, base.Add(3*time.Hour), items[0].LastSeen.UTC())
	require.Equal(t, "ctrl", items[0].Source)
	require.Equal(t, "kubelet", items[1].Source)
	require.Equal(t, int32(2), items[1].Count)
	require.Equal(t, "m-mid", items[1].Message)
	require.Equal(t, "Normal", items[1].Type)

	for i := range 105 {
		_, err := kube.CoreV1().Events("default").Create(ctx, mk(fmt.Sprintf("bulk-%d", i), base.Add(-time.Duration(i+1)*time.Minute), false), metav1.CreateOptions{})
		require.NoError(t, err)
	}
	items, err = f.core.Events(ctx, stream.ObjectRef{Cluster: "dev", GVR: podGVR, Namespace: "default", Name: "p1"})
	require.NoError(t, err)
	require.Len(t, items, 100)
	require.Equal(t, "R-newest", items[0].Reason)
}

func TestOpenExecAudited(t *testing.T) {
	f := newFixture(t)
	release := make(chan struct{})
	var gotHost string
	f.core.execFn = func(ctx context.Context, cfg *rest.Config, _ kubernetes.Interface, req ops.ExecRequest, s *ops.Session, out func([]byte)) error {
		gotHost = cfg.Host
		var input []byte
		var mu sync.Mutex
		s.SetInput(func(b []byte) error { mu.Lock(); input = append(input, b...); mu.Unlock(); return nil })
		out([]byte("hello"))
		select {
		case <-release:
		case <-ctx.Done():
		}
		mu.Lock()
		defer mu.Unlock()
		if string(input) != "ls\n" {
			return fmt.Errorf("input = %q", input)
		}
		return nil
	}
	ctx := context.Background()
	req := ops.ExecRequest{Cluster: "dev", Namespace: "default", Pod: "p1", Container: "app"}
	id, err := f.core.OpenExec(ctx, req)
	require.NoError(t, err)
	require.NotEmpty(t, id)

	require.Eventually(t, func() bool {
		_, ok := f.events.find(func(e event.Event) bool {
			return e.Type == "session-data" && e.SessionID == id && e.Data == "hello"
		})
		return ok
	}, 2*time.Second, 5*time.Millisecond)
	require.NoError(t, f.core.SessionInput(ctx, id, "ls\n"))
	close(release)
	require.Eventually(t, func() bool {
		ev, ok := f.events.find(func(e event.Event) bool { return e.Type == "session-closed" && e.SessionID == id })
		return ok && ev.Error == nil
	}, 2*time.Second, 5*time.Millisecond)
	require.Equal(t, "https://dev", gotHost)

	entries := f.audit.all()
	require.Len(t, entries, 1)
	e := entries[0]
	require.Equal(t, "exec", e.Verb)
	require.Equal(t, "dev", e.Cluster)
	require.Equal(t, "pods", e.Resource)
	require.Equal(t, "v1", e.Version)
	require.Equal(t, "default", e.Namespace)
	require.Equal(t, "p1", e.Name)
	require.Equal(t, "ok", e.Result)

	// A failed open is audited too.
	_, err = f.core.OpenExec(ctx, ops.ExecRequest{Cluster: "missing", Namespace: "default", Pod: "p1"})
	require.Error(t, err)
	entries = f.audit.all()
	require.Len(t, entries, 2)
	require.Equal(t, "error", entries[1].Result)

	// Logs are audited too and emit session-data lines.
	f.core.logsFn = func(ctx context.Context, _ kubernetes.Interface, req ops.LogsRequest, emit func([]string), _ ops.LogOptions) error {
		emit([]string{"line-1", "line-2"})
		return nil
	}
	lid, err := f.core.OpenLogs(ctx, ops.LogsRequest{Cluster: "dev", Namespace: "default", Pod: "p1"})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		ev, ok := f.events.find(func(e event.Event) bool { return e.Type == "session-data" && e.SessionID == lid })
		return ok && len(ev.Lines) == 2 && ev.Lines[0] == "line-1"
	}, 2*time.Second, 5*time.Millisecond)
	entries = f.audit.all()
	require.Len(t, entries, 3)
	require.Equal(t, "open-logs", entries[2].Verb)
}

func TestSessionErrorsAreAPIErrors(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	err := f.core.SessionInput(ctx, "nope", "x")
	require.Equal(t, apierr.NotFound, codeOf(t, err))
	err = f.core.SessionResize(ctx, "nope", 80, 24)
	require.Equal(t, apierr.NotFound, codeOf(t, err))
	err = f.core.CloseSession(ctx, "nope")
	require.Equal(t, apierr.NotFound, codeOf(t, err))
	err = f.core.Unsubscribe(ctx, "nope")
	require.Equal(t, apierr.NotFound, codeOf(t, err))
}

func TestListResourceTypesInvalidatesOnCRDChange(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	fc := f.clusters["dev"]

	types, err := f.core.ListResourceTypes(ctx, "dev")
	require.NoError(t, err)
	require.NotEmpty(t, types)
	require.EqualValues(t, 1, fc.disc.calls.Load())
	_, err = f.core.ListResourceTypes(ctx, "dev")
	require.NoError(t, err)
	require.EqualValues(t, 1, fc.disc.calls.Load(), "second call must hit the cache")

	// A new CRD appears: the cache is dropped and the next call rediscovers.
	fc.disc.add(widgetList)
	_, err = fc.dyn.Resource(crdGVR.ToSchema()).Create(ctx, crd("example.com", "Widget", "widgets", "Size"), metav1.CreateOptions{})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		types, err := f.core.ListResourceTypes(ctx, "dev")
		require.NoError(t, err)
		for _, rt := range types {
			if rt.GVR == widgetGVR {
				return rt.Category == resources.CatCustom && len(rt.Columns) == 1 && rt.Columns[0].Name == "Size"
			}
		}
		return false
	}, 3*time.Second, 10*time.Millisecond)
	calls := fc.disc.calls.Load()
	require.GreaterOrEqual(t, calls, int64(2))

	_, wcols, err := f.core.columnSource("dev", widgetGVR)
	require.NoError(t, err)
	require.Len(t, wcols, 1)
	require.Equal(t, "Size", wcols[0].Header.Name)
	_, wcols2, err := f.core.columnSource("dev", widgetGVR)
	require.NoError(t, err)
	require.Same(t, &wcols[0], &wcols2[0], "compiled CRD columns must be cached")

	// Updating the CRD invalidates again, columns included.
	u, err := fc.dyn.Resource(crdGVR.ToSchema()).Get(ctx, "widgets.example.com", metav1.GetOptions{})
	require.NoError(t, err)
	vers, _, _ := unstructured.NestedSlice(u.Object, "spec", "versions")
	v0 := vers[0].(map[string]any)
	v0["additionalPrinterColumns"] = []any{map[string]any{"name": "Color", "type": "string", "jsonPath": ".spec.color"}}
	require.NoError(t, unstructured.SetNestedSlice(u.Object, vers, "spec", "versions"))
	_, err = fc.dyn.Resource(crdGVR.ToSchema()).Update(ctx, u, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, cols, err := f.core.columnSource("dev", widgetGVR)
		return err == nil && len(cols) == 1 && cols[0].Header.Name == "Color"
	}, 3*time.Second, 10*time.Millisecond)

	// Deleting it invalidates too.
	before := fc.disc.calls.Load()
	require.NoError(t, fc.dyn.Resource(crdGVR.ToSchema()).Delete(ctx, "widgets.example.com", metav1.DeleteOptions{}))
	require.Eventually(t, func() bool {
		_, err := f.core.ListResourceTypes(ctx, "dev")
		return err == nil && fc.disc.calls.Load() > before
	}, 3*time.Second, 10*time.Millisecond)
}

func TestSubscribeRejectsDifferingColumns(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for name, col := range map[string]string{"dev": "Size", "prod": "Color", "ro": "Size"} {
		fc := f.clusters[name]
		fc.disc.add(widgetList)
		_, err := fc.dyn.Resource(crdGVR.ToSchema()).Create(ctx, crd("example.com", "Widget", "widgets", col), metav1.CreateOptions{})
		require.NoError(t, err)
	}
	waitWidgets := func(id string) {
		require.Eventually(t, func() bool {
			types, err := f.core.ListResourceTypes(ctx, id)
			if err != nil {
				return false
			}
			for _, rt := range types {
				if rt.GVR == widgetGVR && len(rt.Columns) == 1 {
					return true
				}
			}
			return false
		}, 3*time.Second, 10*time.Millisecond)
	}
	for _, id := range []string{"dev", "prod", "ro"} {
		waitWidgets(id)
	}

	_, err := f.core.Subscribe(ctx, stream.Query{Clusters: []string{"dev", "prod"}, GVR: widgetGVR})
	require.Equal(t, apierr.Invalid, codeOf(t, err))
	require.Equal(t, "column definitions differ across clusters for widgets", msgOf(t, err))

	id, err := f.core.Subscribe(ctx, stream.Query{Clusters: []string{"dev", "ro"}, GVR: widgetGVR})
	require.NoError(t, err)
	require.NoError(t, f.core.Unsubscribe(ctx, id))
}

func TestDebugCounts(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "1"))
	ctx := context.Background()
	d, err := f.core.Debug(ctx)
	require.NoError(t, err)
	require.Equal(t, DebugInfo{Version: "dev"}, d)

	sub, err := f.core.Subscribe(ctx, stream.Query{Clusters: []string{"dev"}, GVR: cmGVR})
	require.NoError(t, err)
	obj, err := f.core.SubscribeObject(ctx, stream.ObjectRef{Cluster: "dev", GVR: cmGVR, Namespace: "default", Name: "cm1"})
	require.NoError(t, err)
	_, ok := f.events.find(func(e event.Event) bool { return e.Type == stream.EventSnapshot && e.SubID == sub })
	require.True(t, ok)

	release := make(chan struct{})
	f.core.logsFn = func(ctx context.Context, _ kubernetes.Interface, _ ops.LogsRequest, _ func([]string), _ ops.LogOptions) error {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil
	}
	lid, err := f.core.OpenLogs(ctx, ops.LogsRequest{Cluster: "dev", Namespace: "default", Pod: "p1"})
	require.NoError(t, err)

	d, err = f.core.Debug(ctx)
	require.NoError(t, err)
	// CRD informer and cluster-wide configmaps, which the object subscription
	// shares with the list, each with one cold-start timing.
	require.Len(t, d.Timings, 2)
	scopes := map[string]string{}
	for _, st := range d.Timings {
		require.Equal(t, "dev", st.Cluster)
		require.False(t, st.WatchList)
		scopes[st.GVR+"|"+st.Scope] = st.Scope
	}
	require.Contains(t, scopes, "apiextensions.k8s.io/v1, Resource=customresourcedefinitions|")
	require.Contains(t, scopes, "/v1, Resource=configmaps|")
	d.Timings = nil
	require.Equal(t, DebugInfo{Version: "dev", ActiveInformers: 2, Subscriptions: 2, Sessions: 1}, d)

	require.NoError(t, f.core.Unsubscribe(ctx, sub))
	require.NoError(t, f.core.Unsubscribe(ctx, obj))
	require.NoError(t, f.core.CloseSession(ctx, lid))
	require.Eventually(t, func() bool {
		d, _ := f.core.Debug(ctx)
		return d.Subscriptions == 0 && d.Sessions == 0
	}, 2*time.Second, 5*time.Millisecond)
	close(release)
}

func TestSetClusterTagsPersistsAndPatchesInfo(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	require.NoError(t, f.core.SetClusterTags(ctx, "dev", config.ClusterTags{ReadOnly: true}))

	infos, err := f.core.ListClusters(ctx)
	require.NoError(t, err)
	var dev cluster.Info
	for _, i := range infos {
		if i.ID == "dev" {
			dev = i
		}
	}
	require.True(t, dev.Tags.ReadOnly)

	saved, err := config.Load(f.dir)
	require.NoError(t, err)
	require.True(t, saved.Tags("dev").ReadOnly)
	require.True(t, saved.Tags("prod").Production)

	_, err = f.core.Apply(ctx, stream.ObjectRef{Cluster: "dev", GVR: cmGVR, Namespace: "default", Name: "cm1"}, cmYAML, "1")
	require.Equal(t, apierr.Forbidden, codeOf(t, err))

	err = f.core.SetClusterTags(ctx, "missing", config.ClusterTags{})
	require.Equal(t, apierr.NotFound, codeOf(t, err))
}

func TestConnectUnknownClusterIsAPIError(t *testing.T) {
	f := newFixture(t)
	err := f.core.ConnectCluster(context.Background(), "missing")
	require.Equal(t, apierr.NotFound, codeOf(t, err))
	_, err = f.core.ListResourceTypes(context.Background(), "missing")
	require.Equal(t, apierr.NotFound, codeOf(t, err))
}

func TestShutdownClosesSessionsAndRejectsNew(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.core.logsFn = func(ctx context.Context, _ kubernetes.Interface, _ ops.LogsRequest, _ func([]string), _ ops.LogOptions) error {
		<-ctx.Done()
		return ctx.Err()
	}
	id, err := f.core.OpenLogs(ctx, ops.LogsRequest{Cluster: "dev", Namespace: "default", Pod: "p1"})
	require.NoError(t, err)
	f.core.Shutdown(5 * time.Second)
	_, ok := f.events.find(func(e event.Event) bool { return e.Type == "session-closed" && e.SessionID == id })
	require.True(t, ok)

	_, err = f.core.Subscribe(ctx, stream.Query{Clusters: []string{"dev"}, GVR: cmGVR})
	require.Error(t, err)
	f.core.Shutdown(5 * time.Second) // idempotent
}

func TestBootstrap(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SPAR_HOME", filepath.Join(home, "spar"))
	t.Setenv("KUBECONFIG", filepath.Join(home, "missing-kubeconfig"))
	t.Setenv("KUBE_FEATURE_WatchListClient", "")
	require.NoError(t, os.Unsetenv("KUBE_FEATURE_WatchListClient"))

	c, shutdown, err := Bootstrap(context.Background(), func(event.Event) {}, Options{})
	require.NoError(t, err)
	require.NotNil(t, c)
	require.Equal(t, "true", os.Getenv("KUBE_FEATURE_WatchListClient"))
	st, err := os.Stat(filepath.Join(home, "spar"))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), st.Mode().Perm())
	_, err = os.Stat(filepath.Join(home, "spar", "audit.jsonl"))
	require.NoError(t, err)
	infos, err := c.ListClusters(context.Background())
	require.NoError(t, err)
	require.Empty(t, infos)
	shutdown()
	shutdown() // idempotent

	// A user-set value is respected.
	t.Setenv("KUBE_FEATURE_WatchListClient", "false")
	_, shutdown, err = Bootstrap(context.Background(), func(event.Event) {}, Options{})
	require.NoError(t, err)
	require.Equal(t, "false", os.Getenv("KUBE_FEATURE_WatchListClient"))
	shutdown()
}

func TestSetHotbarPersists(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	got, err := f.core.GetHotbar(ctx)
	require.NoError(t, err)
	require.Empty(t, got)

	require.NoError(t, f.core.SetHotbar(ctx, []string{"prod", "dev", "prod"}))
	got, err = f.core.GetHotbar(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"prod", "dev"}, got)

	saved, err := config.Load(f.dir)
	require.NoError(t, err)
	require.Equal(t, []string{"prod", "dev"}, saved.Hotbar)
	// Persisting the hotbar keeps the tags already in the config.
	require.True(t, saved.Tags("prod").Production)
}

func TestSetHotbarRaceWithManager(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 25 {
				if (i+j)%2 == 0 {
					assert.NoError(t, f.core.SetHotbar(ctx, []string{"dev", "prod"}))
				} else {
					assert.NoError(t, f.core.SetClusterTags(ctx, "dev", config.ClusterTags{Color: "red"}))
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 100 {
			_, _ = f.core.GetHotbar(ctx)
			_, _ = f.core.ListClusters(ctx)
			f.core.clusters.Reload()
		}
	}()
	wg.Wait()
}

// Spar never dials implicitly: only ConnectCluster contacts a cluster.
func TestClusterCallsNeverDialImplicitly(t *testing.T) {
	f := newFixtureWith(t, false)
	ctx := context.Background()
	ref := stream.ObjectRef{Cluster: "dev", GVR: cmGVR, Namespace: "default", Name: "cm1"}
	calls := map[string]func() error{
		"Subscribe": func() error {
			_, err := f.core.Subscribe(ctx, stream.Query{Clusters: []string{"dev"}, GVR: cmGVR})
			return err
		},
		"SubscribeObject":   func() error { _, err := f.core.SubscribeObject(ctx, ref); return err },
		"ListResourceTypes": func() error { _, err := f.core.ListResourceTypes(ctx, "dev"); return err },
		"Get":               func() error { _, err := f.core.Get(ctx, ref, GetOptions{}); return err },
		"Events":            func() error { _, err := f.core.Events(ctx, ref); return err },
		"Apply":             func() error { _, err := f.core.Apply(ctx, ref, cmYAML, "1"); return err },
		"Delete":            func() error { return f.core.Delete(ctx, ref, DeleteOptions{}) },
		"ClusterSummary":    func() error { _, err := f.core.ClusterSummary(ctx, "dev"); return err },
		"OpenLogs": func() error {
			_, err := f.core.OpenLogs(ctx, ops.LogsRequest{Cluster: "dev", Namespace: "default", Pod: "p"})
			return err
		},
		"OpenExec": func() error {
			_, err := f.core.OpenExec(ctx, ops.ExecRequest{Cluster: "dev", Namespace: "default", Pod: "p"})
			return err
		},
	}
	for name, call := range calls {
		err := call()
		require.Error(t, err, name)
		require.Equal(t, apierr.Unreachable, codeOf(t, err), name)
		require.Contains(t, msgOf(t, err), "not connected; connect it first", name)
	}
	require.Zero(t, f.dials.Load(), "a cluster call dialled without ConnectCluster")

	require.NoError(t, f.core.ConnectCluster(ctx, "dev"))
	require.EqualValues(t, 1, f.dials.Load())
	_, err := f.core.ListResourceTypes(ctx, "dev")
	require.NoError(t, err)
}
