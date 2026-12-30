package stream

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/resources"
)

func TestMatcherSearchAcrossFields(t *testing.T) {
	r := Row{Name: "Api-Server", Namespace: "Prod", Cells: []string{"Running", "3"}, Labels: map[string]string{"app": "Shop"}}
	for _, s := range []string{"", "api-s", "PROD", "app=shop", "runn"} {
		m, err := Matcher(Query{Search: s})
		require.NoError(t, err)
		require.True(t, m(r), s)
	}
	m, _ := Matcher(Query{Search: "nomatch"})
	require.False(t, m(r))
}

func TestMatcherBadSelectorInvalid(t *testing.T) {
	_, err := Matcher(Query{LabelSelector: "a in ("})
	require.Error(t, err)
	ae := apierr.As(err)
	require.NotNil(t, ae)
	require.Equal(t, apierr.Invalid, ae.Code)
}

func TestMatcherLabelSelector(t *testing.T) {
	m, err := Matcher(Query{LabelSelector: "app=x"})
	require.NoError(t, err)
	require.True(t, m(Row{Labels: map[string]string{"app": "x"}}))
	require.False(t, m(Row{Labels: map[string]string{"app": "y"}}))
}

func TestMatcherNamespaceSetIgnoresClusterScoped(t *testing.T) {
	m, err := Matcher(Query{Namespaces: []string{"a"}})
	require.NoError(t, err)
	require.True(t, m(Row{Namespace: "a"}))
	require.False(t, m(Row{Namespace: "b"}))
	require.True(t, m(Row{Namespace: ""}))
}

func TestBuildRowFromMetadata(t *testing.T) {
	ts := metav1.NewTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	pm := &metav1.PartialObjectMetadata{}
	pm.APIVersion, pm.Kind = "v1", "Pod"
	pm.Name, pm.Namespace, pm.UID, pm.ResourceVersion = "p", "ns", "u1", "7"
	pm.CreationTimestamp = ts
	pm.Labels = map[string]string{"a": "b"}
	cols := []resources.ColumnDef{{Value: func(u *unstructured.Unstructured) string { return u.GetName() }}}
	row := BuildRow("c1", pm, cols)
	require.Equal(t, "c1/u1", row.Key)
	require.Equal(t, "u1", row.UID)
	require.Equal(t, "ns", row.Namespace)
	require.Equal(t, "7", row.ResourceVersion)
	require.Equal(t, []string{"p"}, row.Cells)
	require.Equal(t, "b", row.Labels["a"])
	require.True(t, row.CreatedAt.Equal(ts.Time))

	u := &unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"name": "x"}}}
	row = BuildRow("c", u, nil)
	require.NotNil(t, row.Cells)
	require.NotNil(t, row.Labels)
	b, _ := json.Marshal(row)
	require.Contains(t, string(b), `"cells":[]`)
	require.Contains(t, string(b), `"labels":{}`)
}

func TestBuildRowCarriesAcceleratorForNodesOnly(t *testing.T) {
	node := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Node",
		"metadata": map[string]any{"name": "n1", "uid": "u1", "labels": map[string]any{"nvidia.com/gpu.product": "NVIDIA-H100-80GB-HBM3"}},
		"status":   map[string]any{"capacity": map[string]any{"nvidia.com/gpu": "8"}, "allocatable": map[string]any{"nvidia.com/gpu": "8"}},
	}}
	row := BuildRow("c", node, nil)
	require.NotNil(t, row.Accelerator)
	require.Equal(t, "nvidia", row.Accelerator.Vendor)
	require.Equal(t, "Hopper", row.Accelerator.Family)
	b, _ := json.Marshal(row)
	require.Contains(t, string(b), `"accelerator":{"vendor":"nvidia","family":"Hopper"`)

	cpuNode := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Node", "metadata": map[string]any{"name": "n2"},
	}}
	row = BuildRow("c", cpuNode, nil)
	require.Nil(t, row.Accelerator)
	b, _ = json.Marshal(row)
	require.NotContains(t, string(b), "accelerator")

	pod := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"name": "p", "namespace": "ns"},
		"spec":   map[string]any{"containers": []any{map[string]any{"name": "c", "resources": map[string]any{"limits": map[string]any{"nvidia.com/gpu": "1"}}}}},
		"status": map[string]any{"capacity": map[string]any{"nvidia.com/gpu": "8"}},
	}}
	require.Nil(t, BuildRow("c", pod, nil).Accelerator)
	b, _ = json.Marshal(BuildRow("c", pod, nil))
	require.NotContains(t, string(b), "accelerator")
}

// ObjectRef crosses the Wails boundary; its JSON keys are camelCase.
func TestObjectRefJSONKeysAreCamelCase(t *testing.T) {
	ref := ObjectRef{Cluster: "c", GVR: resources.GVR{Version: "v1", Resource: "pods"}, Namespace: "ns", Name: "p"}
	b, err := json.Marshal(ref)
	require.NoError(t, err)
	require.JSONEq(t, `{"cluster":"c","gvr":{"group":"","version":"v1","resource":"pods"},"namespace":"ns","name":"p"}`, string(b))
	var back ObjectRef
	require.NoError(t, json.Unmarshal(b, &back))
	require.Equal(t, ref, back)
}

// podObj builds a Pod from a YAML-ish map tree.
func podObj(spec, status map[string]any, meta map[string]any) *unstructured.Unstructured {
	m := map[string]any{"name": "p", "namespace": "ns", "uid": "u1"}
	for k, v := range meta {
		m[k] = v
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod", "metadata": m, "spec": spec, "status": status,
	}}
}

func TestRowContainersInitFirstWithStates(t *testing.T) {
	always := "Always"
	pod := podObj(
		map[string]any{
			"initContainers": []any{
				map[string]any{"name": "setup"},
				map[string]any{"name": "proxy", "restartPolicy": always},
			},
			"containers": []any{map[string]any{"name": "app"}, map[string]any{"name": "logger"}, map[string]any{"name": "late"}},
		},
		map[string]any{
			"phase": "Running",
			// Status order differs from spec order on purpose.
			"containerStatuses": []any{
				map[string]any{"name": "logger", "ready": false, "restartCount": int64(4),
					"state": map[string]any{"terminated": map[string]any{"exitCode": int64(137), "reason": "Error"}}},
				map[string]any{"name": "app", "ready": true, "restartCount": int64(1),
					"state": map[string]any{"running": map[string]any{"startedAt": "2026-10-20T00:00:00Z"}}},
			},
			"initContainerStatuses": []any{
				map[string]any{"name": "setup", "ready": false,
					"state": map[string]any{"terminated": map[string]any{"exitCode": int64(0), "reason": "Completed"}}},
				map[string]any{"name": "proxy", "ready": true,
					"state": map[string]any{"running": map[string]any{}}},
			},
		}, nil)
	row := BuildRow("c", pod, nil)
	require.Equal(t, []resources.ContainerState{
		{Name: "setup", Init: true, State: "terminated", Reason: "Completed", ExitCode: 0},
		{Name: "proxy", Init: true, Sidecar: true, State: "running", Ready: true},
		{Name: "app", State: "running", Ready: true, Restarts: 1},
		{Name: "logger", State: "terminated", Reason: "Error", ExitCode: 137, Restarts: 4},
		{Name: "late", State: ""},
	}, row.Containers)
	b, _ := json.Marshal(row)
	require.Contains(t, string(b), `"containers":[{"name":"setup","init":true,"state":"terminated","ready":false,"reason":"Completed","exitCode":0,"restarts":0}`)

	cm := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "x"}}}
	b, _ = json.Marshal(BuildRow("c", cm, nil))
	require.NotContains(t, string(b), "containers")
	require.NotContains(t, string(b), "warning")
	require.NotContains(t, string(b), "notReadySince")
}

func TestPodWarningCrashLoop(t *testing.T) {
	pod := podObj(
		map[string]any{"containers": []any{map[string]any{"name": "app"}}},
		map[string]any{"phase": "Running", "containerStatuses": []any{
			map[string]any{"name": "app", "restartCount": int64(7),
				"state":     map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}},
				"lastState": map[string]any{"terminated": map[string]any{"reason": "OOMKilled", "exitCode": int64(137)}}},
		}}, nil)
	pod.Object["status"].(map[string]any)["conditions"] = []any{
		map[string]any{"type": "Ready", "status": "False", "lastTransitionTime": "2026-10-20T11:00:00Z"},
	}
	row := BuildRow("c", pod, nil)
	require.Equal(t, "CrashLoopBackOff: container app", row.Warning)
	require.Equal(t, "2026-10-20T11:00:00Z", row.NotReadySince)
	b, _ := json.Marshal(row)
	require.Contains(t, string(b), `"warning":"CrashLoopBackOff: container app"`)
}

func TestControlledByOwner(t *testing.T) {
	pod := podObj(map[string]any{"containers": []any{}}, map[string]any{}, map[string]any{
		"ownerReferences": []any{
			map[string]any{"apiVersion": "v1", "kind": "Node", "name": "not-controller", "uid": "x"},
			map[string]any{"apiVersion": "apps/v1", "kind": "ReplicaSet", "name": "web-5d8f", "uid": "y", "controller": true},
		},
	})
	row := BuildRow("c", pod, nil)
	require.Equal(t, &resources.OwnerLink{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "web-5d8f"}, row.Owner)
	b, _ := json.Marshal(row)
	require.Contains(t, string(b), `"owner":{"apiVersion":"apps/v1","kind":"ReplicaSet","name":"web-5d8f"}`)

	orphan := podObj(map[string]any{}, map[string]any{}, nil)
	require.Nil(t, BuildRow("c", orphan, nil).Owner)
}

// A static pod's row carries the UID its kubelet events use.
func TestBuildRowMirrorPod(t *testing.T) {
	pod := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "etcd", "uid": "u", "annotations": map[string]any{"kubernetes.io/config.mirror": "hash"}},
	}}
	if got := BuildRow("c", pod, nil).MirrorUID; got != "hash" {
		t.Errorf("MirrorUID = %q, want %q", got, "hash")
	}
}
