package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/ai"
	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

func object(apiVersion, kind, ns, name string, fields map[string]any) *unstructured.Unstructured {
	meta := map[string]any{"name": name, "uid": "uid-" + name}
	if ns != "" {
		meta["namespace"] = ns
	}
	o := map[string]any{"apiVersion": apiVersion, "kind": kind, "metadata": meta}
	for k, v := range fields {
		o[k] = v
	}
	return &unstructured.Unstructured{Object: o}
}

func evidenceSources(t *testing.T, f *fixture, ref stream.ObjectRef) (string, []string, []string) {
	t.Helper()
	conn, err := f.core.conn(context.Background(), ref.Cluster)
	require.NoError(t, err)
	ev, kind, done, err := f.core.aiEvidence(context.Background(), conn, ref)
	defer func() { require.NoError(t, done()) }()
	require.NoError(t, err)
	var logs, related []string
	for _, l := range ev.Logs {
		name := l.Container
		if l.Previous {
			name += " previous"
		}
		buf := make([]byte, 64)
		n, _ := l.Log.Read(buf)
		logs = append(logs, name+": "+string(buf[:n]))
	}
	for _, r := range ev.Related {
		related = append(related, r.GetKind()+" "+r.GetName())
	}
	return kind, logs, related
}

func TestAIEvidence_Pod(t *testing.T) {
	selector := map[string]any{"matchLabels": map[string]any{"app": "api"}}
	pod := object("v1", "Pod", "default", "api", map[string]any{
		"spec": map[string]any{
			"nodeName": "n1",
			"volumes":  []any{map[string]any{"name": "d", "persistentVolumeClaim": map[string]any{"claimName": "data"}}},
		},
		"status": map[string]any{"containerStatuses": []any{
			map[string]any{"name": "app", "restartCount": int64(2), "state": map[string]any{"waiting": map[string]any{}}},
			map[string]any{"name": "sidecar", "state": map[string]any{"waiting": map[string]any{}}},
		}},
	})
	pod.SetLabels(map[string]string{"app": "api"})
	controller := true
	pod.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "api-1", UID: "uid-api-1", Controller: &controller}})
	f := newFixture(t, pod)
	dev := f.clusters["dev"]
	add := func(o *unstructured.Unstructured, resource string) {
		gv := o.GroupVersionKind().GroupVersion()
		require.NoError(t, dev.dyn.Tracker().Create(gv.WithResource(resource), o, o.GetNamespace()))
	}
	add(object("v1", "Node", "", "n1", nil), "nodes")
	add(object("v1", "PersistentVolumeClaim", "default", "data", map[string]any{"spec": map[string]any{"volumeName": "pv1"}}), "persistentvolumeclaims")
	add(object("v1", "PersistentVolume", "", "pv1", nil), "persistentvolumes")
	add(object("v1", "Service", "default", "api", map[string]any{"spec": map[string]any{"selector": map[string]any{"app": "api"}}}), "services")
	add(object("v1", "Service", "default", "other", map[string]any{"spec": map[string]any{"selector": map[string]any{"app": "no"}}}), "services")
	slice := object("discovery.k8s.io/v1", "EndpointSlice", "default", "api-x", nil)
	slice.SetLabels(map[string]string{"kubernetes.io/service-name": "api"})
	add(slice, "endpointslices")
	add(object("autoscaling/v2", "HorizontalPodAutoscaler", "default", "hpa", map[string]any{
		"spec": map[string]any{"scaleTargetRef": map[string]any{"kind": "Deployment", "name": "api"}},
	}), "horizontalpodautoscalers")
	add(object("policy/v1", "PodDisruptionBudget", "default", "pdb", map[string]any{"spec": map[string]any{"selector": selector}}), "poddisruptionbudgets")
	add(object("networking.k8s.io/v1", "NetworkPolicy", "default", "np", map[string]any{"spec": map[string]any{"podSelector": map[string]any{}}}), "networkpolicies")

	// The owner chain: ReplicaSet, then Deployment.
	dev.disc.add(&metav1.APIResourceList{GroupVersion: "apps/v1", APIResources: []metav1.APIResource{
		{Name: "replicasets", Kind: "ReplicaSet", Namespaced: true, Verbs: lw},
		{Name: "deployments", Kind: "Deployment", Namespaced: true, Verbs: lw},
	}})
	require.NoError(t, dev.conn.Metadata.(interface {
		Tracker() k8stesting.ObjectTracker
	}).Tracker().Create(
		appsv1.SchemeGroupVersion.WithResource("replicasets"), &metav1.PartialObjectMetadata{
			TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSet"},
			ObjectMeta: metav1.ObjectMeta{Name: "api-1", Namespace: "default", UID: "uid-api-1", OwnerReferences: []metav1.OwnerReference{
				{APIVersion: "apps/v1", Kind: "Deployment", Name: "api", UID: "uid-dep", Controller: &controller},
			}},
		}, "default"))
	var asked []string
	dev.kube.PrependReactor("list", "events", func(a k8stesting.Action) (bool, runtime.Object, error) {
		asked = append(asked, a.(k8stesting.ListAction).GetListRestrictions().Fields.String())
		return true, &corev1.EventList{Items: []corev1.Event{{Reason: "BackOff"}}}, nil
	})

	kind, logs, related := evidenceSources(t, f, stream.ObjectRef{Cluster: "dev", GVR: podGVR, Namespace: "default", Name: "api"})
	assert.Equal(t, "Pod", kind)
	assert.Equal(t, []string{"app: fake logs", "app previous: fake logs"}, logs, "a container that never started has no log")
	assert.Equal(t, []string{
		"Node n1", "PersistentVolumeClaim data", "PersistentVolume pv1", "Service api", "EndpointSlice api-x", "HorizontalPodAutoscaler hpa",
		"PodDisruptionBudget pdb", "NetworkPolicy np",
	}, related)
	assert.Equal(t, []string{"involvedObject.uid=uid-api", "involvedObject.uid=uid-api-1", "involvedObject.uid=uid-dep"}, asked)
}

func TestAIEvidence_OtherKinds(t *testing.T) {
	f := newFixture(t)
	dev := f.clusters["dev"]
	add := func(o *unstructured.Unstructured, resource string) {
		gv := o.GroupVersionKind().GroupVersion()
		require.NoError(t, dev.dyn.Tracker().Create(gv.WithResource(resource), o, o.GetNamespace()))
	}
	add(object("v1", "PersistentVolumeClaim", "default", "data", map[string]any{"spec": map[string]any{"volumeName": "pv1"}}), "persistentvolumeclaims")
	add(object("v1", "PersistentVolume", "", "pv1", map[string]any{"spec": map[string]any{"claimRef": map[string]any{"namespace": "default", "name": "data"}}}), "persistentvolumes")
	add(object("v1", "Service", "default", "api", nil), "services")
	slice := object("discovery.k8s.io/v1", "EndpointSlice", "default", "api-x", nil)
	slice.SetLabels(map[string]string{"kubernetes.io/service-name": "api"})
	add(slice, "endpointslices")
	for _, tc := range []struct {
		ref  stream.ObjectRef
		want []string
	}{
		{stream.ObjectRef{Cluster: "dev", GVR: pvcGVR, Namespace: "default", Name: "data"}, []string{"PersistentVolume pv1"}},
		{stream.ObjectRef{Cluster: "dev", GVR: pvsGVR, Name: "pv1"}, []string{"PersistentVolumeClaim data"}},
		{stream.ObjectRef{Cluster: "dev", GVR: servicesGVR, Namespace: "default", Name: "api"}, []string{"EndpointSlice api-x"}},
	} {
		_, _, related := evidenceSources(t, f, tc.ref)
		assert.Equal(t, tc.want, related, tc.ref.Name)
	}
}

func TestStartAI_LogErrors(t *testing.T) {
	pod := object("v1", "Pod", "default", "api", map[string]any{
		"status": map[string]any{"containerStatuses": []any{
			map[string]any{"name": "app", "state": map[string]any{"running": map[string]any{}}},
		}},
	})
	for name, tc := range map[string]struct {
		err     error
		expired bool
		line    string
	}{
		"unauthorized": {err: apierrors.NewUnauthorized("no"), expired: true},
		"forbidden":    {err: apierrors.NewForbidden(corev1.Resource("pods/log"), "api", errors.New("no")), line: "[logs unavailable: forbidden]"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, pod)
			f.core.aiKeys = &fakeSecrets{values: map[string]string{}}
			model := &scriptedAI{events: textReply("ok")}
			f.core.newAI = func(config.AIProvider, string) (ai.Provider, error) { return model, nil }
			saveAI(t, f, config.AI{Providers: []config.AIProvider{{Name: "p", Kind: "openaicompat", BaseURL: "http://localhost:1/v1", Model: "m"}}})
			f.clusters["dev"].kube.PrependReactor("get", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
				return a.GetSubresource() == "log", nil, tc.err
			})
			ref := stream.ObjectRef{Cluster: "dev", GVR: podGVR, Namespace: "default", Name: "api"}
			preview, err := f.core.PreviewAI(context.Background(), diagnose(ref))
			if tc.expired {
				require.Error(t, err)
				assert.Equal(t, apierr.AuthExpired, codeOf(t, err))
				_, err = f.core.conn(context.Background(), "dev")
				assert.Error(t, err, "the connection is dropped")
				assert.Empty(t, model.requests())
				return
			}
			require.NoError(t, err)
			assert.Contains(t, preview.Body, tc.line)
		})
	}
}

// previewPod is the preview of a pod "api" in a fixture holding it.
func previewPod(t *testing.T, f *fixture) string {
	t.Helper()
	saveAI(t, f, config.AI{Providers: []config.AIProvider{{Name: "p", Kind: "openaicompat", BaseURL: "http://localhost:1/v1", Model: "m"}}})
	p, err := f.core.PreviewAI(context.Background(), diagnose(stream.ObjectRef{Cluster: "dev", GVR: podGVR, Namespace: "default", Name: "api"}))
	require.NoError(t, err)
	return p.Body
}

func TestAIEvidence_EphemeralContainerLogs(t *testing.T) {
	f := newFixture(t, object("v1", "Pod", "default", "api", map[string]any{
		"status": map[string]any{"ephemeralContainerStatuses": []any{
			map[string]any{"name": "debugger-x", "state": map[string]any{"running": map[string]any{}}},
		}},
	}))
	assert.Contains(t, previewPod(t, f), `<cluster-data source="logs debugger-x">`)
}

// An empty selector selects every pod, labelled or not.
func TestAIEvidence_UnlabelledPod(t *testing.T) {
	f := newFixture(t, object("v1", "Pod", "default", "api", nil))
	dev := f.clusters["dev"]
	add := func(o *unstructured.Unstructured, resource string) {
		require.NoError(t, dev.dyn.Tracker().Create(o.GroupVersionKind().GroupVersion().WithResource(resource), o, "default"))
	}
	add(object("policy/v1", "PodDisruptionBudget", "default", "all-pdb", map[string]any{"spec": map[string]any{"selector": map[string]any{}}}), "poddisruptionbudgets")
	add(object("policy/v1", "PodDisruptionBudget", "default", "none-pdb", map[string]any{"spec": map[string]any{}}), "poddisruptionbudgets")
	add(object("networking.k8s.io/v1", "NetworkPolicy", "default", "all-np", map[string]any{"spec": map[string]any{"podSelector": map[string]any{}}}), "networkpolicies")
	add(object("autoscaling/v2", "HorizontalPodAutoscaler", "default", "hpa", map[string]any{
		"spec": map[string]any{"scaleTargetRef": map[string]any{"kind": "Pod", "name": "api"}},
	}), "horizontalpodautoscalers")
	add(object("v1", "Service", "default", "no-selector", nil), "services")
	_, _, related := evidenceSources(t, f, stream.ObjectRef{Cluster: "dev", GVR: podGVR, Namespace: "default", Name: "api"})
	assert.Equal(t, []string{"HorizontalPodAutoscaler hpa", "PodDisruptionBudget all-pdb", "NetworkPolicy all-np"}, related)
}

func TestAIEvidence_ListContinues(t *testing.T) {
	pdb := func(name string, selector map[string]any) unstructured.Unstructured {
		return *object("policy/v1", "PodDisruptionBudget", "default", name, map[string]any{"spec": map[string]any{"selector": selector}})
	}
	for name, endless := range map[string]bool{"second page": false, "endless": true} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, object("v1", "Pod", "default", "api", nil))
			pages := 0
			f.clusters["dev"].dyn.PrependReactor("list", "poddisruptionbudgets", func(a k8stesting.Action) (bool, runtime.Object, error) {
				pages++
				list := &unstructured.UnstructuredList{Object: map[string]any{"apiVersion": "policy/v1", "kind": "PodDisruptionBudgetList"}}
				if a.(k8stesting.ListActionImpl).ListOptions.Continue == "" {
					list.SetContinue("next")
					return true, list, nil
				}
				list.Items = []unstructured.Unstructured{pdb("later", map[string]any{})}
				if endless {
					list.SetContinue("next")
				}
				return true, list, nil
			})
			body := previewPod(t, f)
			assert.Contains(t, body, "name: later")
			if endless {
				assert.Equal(t, maxListPages, pages)
				assert.Contains(t, body, "<cluster-data source=\"related\">")
			} else {
				assert.Equal(t, 2, pages)
				assert.NotContains(t, body, "<cluster-data source=\"related\">")
			}
		})
	}
}

// workloadPod is a pod of app "web" controlled by owner, running and ready
// unless status says otherwise.
func workloadPod(name, owner string, status map[string]any) *unstructured.Unstructured {
	if status == nil {
		status = map[string]any{
			"conditions":        []any{map[string]any{"type": "Ready", "status": "True"}},
			"containerStatuses": []any{map[string]any{"name": "app", "state": map[string]any{"running": map[string]any{}}}},
		}
	}
	return ownedBy(object("v1", "Pod", "default", name, map[string]any{"status": status}), owner)
}

// ownedBy labels o as app "web" and makes the object named owner its controller.
func ownedBy(o *unstructured.Unstructured, owner string) *unstructured.Unstructured {
	controller := true
	o.SetLabels(map[string]string{"app": "web"})
	o.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: owner, UID: types.UID("uid-" + owner), Controller: &controller}})
	return o
}

func crashLoop() map[string]any {
	return map[string]any{"containerStatuses": []any{map[string]any{
		"name": "app", "restartCount": int64(4),
		"state": map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}},
	}}}
}

// workloadPreview is the preview of the app "web" workload of resource, in a
// fixture holding it and objs, whose pod "web-bad" has a BackOff event.
func workloadPreview(t *testing.T, resource, kind string, window int, objs ...runtime.Object) string {
	t.Helper()
	workload := object("apps/v1", kind, "default", "web", map[string]any{
		"spec": map[string]any{"selector": map[string]any{"matchLabels": map[string]any{"app": "web"}}},
	})
	f := newFixture(t, append(objs, workload)...)
	f.clusters["dev"].kube.PrependReactor("list", "events", func(a k8stesting.Action) (bool, runtime.Object, error) {
		list := &corev1.EventList{}
		if a.(k8stesting.ListAction).GetListRestrictions().Fields.String() == "involvedObject.uid=uid-web-bad" {
			list.Items = []corev1.Event{{Type: "Warning", Reason: "BackOff", Message: "Back-off restarting failed container", Count: 1}}
		}
		return true, list, nil
	})
	f.core.aiKeys = &fakeSecrets{values: map[string]string{}}
	f.core.newAI = func(config.AIProvider, string) (ai.Provider, error) { return &scriptedAI{window: window}, nil }
	saveAI(t, f, config.AI{Providers: []config.AIProvider{{Name: "p", Kind: "openaicompat", BaseURL: "http://localhost:1/v1", Model: "m"}}})
	ref := stream.ObjectRef{Cluster: "dev", GVR: resources.GVR{Group: "apps", Version: "v1", Resource: resource}, Namespace: "default", Name: "web"}
	p, err := f.core.PreviewAI(context.Background(), diagnose(ref))
	require.NoError(t, err)
	return p.Body
}

func TestAIEvidence_DeploymentPods(t *testing.T) {
	body := workloadPreview(t, "deployments", "Deployment", 0,
		ownedBy(object("apps/v1", "ReplicaSet", "default", "web-1", nil), "web"),
		ownedBy(object("apps/v1", "ReplicaSet", "default", "stray", nil), "other"),
		workloadPod("web-bad", "web-1", crashLoop()),
		workloadPod("stray-pod", "stray", crashLoop()), // matches the selector only
	)
	assert.Contains(t, body, "status Pod default/web-bad")
	assert.Contains(t, body, "CrashLoopBackOff")
	assert.Contains(t, body, "Pod default/web-bad (x1): Back-off restarting failed container")
	assert.Contains(t, body, "logs web-bad app")
	assert.Contains(t, body, "logs web-bad app (previous)")
	assert.NotContains(t, body, "stray-pod")
}

func TestAIEvidence_WorkloadPodsCapped(t *testing.T) {
	var pods []runtime.Object
	for i := range 19 {
		pods = append(pods, workloadPod(fmt.Sprintf("web-%02d", i), "web", nil))
	}
	pods = append(pods, workloadPod("web-bad", "web", crashLoop()))
	for resource, kind := range map[string]string{"statefulsets": "StatefulSet", "daemonsets": "DaemonSet", "replicasets": "ReplicaSet"} {
		t.Run(kind, func(t *testing.T) {
			body := workloadPreview(t, resource, kind, 0, pods...)
			assert.Equal(t, maxWorkloadPods, strings.Count(body, "status Pod "))
			assert.Contains(t, body, "status Pod default/web-bad")
			assert.Contains(t, body, "logs web-bad app")
		})
	}
}

func TestAIEvidence_WorkloadPodsBudget(t *testing.T) {
	bad := crashLoop()
	bad["message"] = strings.Repeat("long pod status line ", 400)
	const window = 2000
	body := workloadPreview(t, "statefulsets", "StatefulSet", window, workloadPod("web-bad", "web", bad))
	assert.Contains(t, body, "status Pod default/web-bad")
	assert.Contains(t, body, "[truncated]")
	assert.NotContains(t, body, "logs web-bad app", "lower blocks are dropped first")
	assert.LessOrEqual(t, ai.EstimateTokens(body), int(window*contextShare)+100)
}
