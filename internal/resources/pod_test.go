package resources

import (
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func pod(status map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "p", "namespace": "ns"},
		"spec":     map[string]any{"containers": []any{map[string]any{"name": "app"}}},
		"status":   status,
	}}
}

func TestQoSColumn(t *testing.T) {
	defs := ColumnsFor(schema.GroupKind{Kind: "Pod"}, "v1", nil)
	var names []string
	for _, h := range headers(defs) {
		names = append(names, h.Name)
	}
	want := []string{"Ready", "Status", "Restarts", "GPUs", "Node", "QoS", "Controlled By"}
	if len(names) != len(want) {
		t.Fatalf("headers %v", names)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("headers %v", names)
		}
	}
	u := pod(map[string]any{"qosClass": "Burstable"})
	u.SetOwnerReferences(nil)
	u.Object["metadata"].(map[string]any)["ownerReferences"] = []any{
		map[string]any{"apiVersion": "apps/v1", "kind": "ReplicaSet", "name": "web-1", "uid": "u", "controller": true},
	}
	c := cells(t, schema.GroupKind{Kind: "Pod"}, nil, u)
	if c["QoS"] != "Burstable" || c["Controlled By"] != "ReplicaSet/web-1" {
		t.Fatalf("%v", c)
	}
	if c := cells(t, schema.GroupKind{Kind: "Pod"}, nil, pod(map[string]any{})); c["QoS"] != "" || c["Controlled By"] != "" {
		t.Fatalf("%v", c)
	}
}

func TestPodWarningPriorities(t *testing.T) {
	now := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	readyFalse := func(ago time.Duration) map[string]any {
		return map[string]any{"type": "Ready", "status": "False", "reason": "ContainersNotReady",
			"lastTransitionTime": now.Add(-ago).Format(time.RFC3339)}
	}
	cases := []struct {
		name   string
		status map[string]any
		want   string
	}{
		{"healthy", map[string]any{"phase": "Running", "conditions": []any{
			map[string]any{"type": "Ready", "status": "True", "lastTransitionTime": now.Add(-time.Hour).Format(time.RFC3339)}}}, ""},
		{"image pull on init", map[string]any{"phase": "Pending",
			"initContainerStatuses": []any{map[string]any{"name": "init", "state": map[string]any{"waiting": map[string]any{"reason": "ImagePullBackOff"}}}}},
			"ImagePullBackOff: container init"},
		{"err image pull", map[string]any{"phase": "Pending",
			"containerStatuses": []any{map[string]any{"name": "app", "state": map[string]any{"waiting": map[string]any{"reason": "ErrImagePull"}}}}},
			"ErrImagePull: container app"},
		// Not-ready is judged live in the UI from notReadySince, never here.
		{"not ready is not a server warning", map[string]any{"phase": "Running", "conditions": []any{readyFalse(time.Hour)}}, ""},
		{"crashloop", map[string]any{"phase": "Running", "conditions": []any{readyFalse(time.Hour)},
			"containerStatuses": []any{map[string]any{"name": "app", "state": map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}}}}},
			"CrashLoopBackOff: container app"},
		{"evicted shows on a failed pod", map[string]any{"phase": "Failed", "reason": "Evicted", "message": "low on memory",
			"conditions": []any{readyFalse(time.Hour)}}, "Evicted: low on memory"},
		{"evicted", map[string]any{"phase": "Failed", "reason": "Evicted", "message": "The node was low on resource: memory."},
			"Evicted: The node was low on resource: memory."},
		{"oom in last state", map[string]any{"phase": "Running", "containerStatuses": []any{map[string]any{"name": "app",
			"state":     map[string]any{"running": map[string]any{}},
			"lastState": map[string]any{"terminated": map[string]any{"reason": "OOMKilled", "exitCode": int64(137)}}}}},
			"OOMKilled: container app (last termination)"},
	}
	for _, tc := range cases {
		if got := PodWarning(pod(tc.status)); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

func TestPodNotReadySince(t *testing.T) {
	ts := "2026-10-20T11:00:00Z"
	cond := func(status string) []any {
		return []any{map[string]any{"type": "Ready", "status": status, "lastTransitionTime": ts}}
	}
	cases := []struct {
		name   string
		status map[string]any
		want   string
	}{
		{"running not ready", map[string]any{"phase": "Running", "conditions": cond("False")}, ts},
		{"pending not ready", map[string]any{"phase": "Pending", "conditions": cond("False")}, ts},
		{"ready", map[string]any{"phase": "Running", "conditions": cond("True")}, ""},
		{"failed pods are skipped", map[string]any{"phase": "Failed", "conditions": cond("False")}, ""},
		{"succeeded pods are skipped", map[string]any{"phase": "Succeeded", "conditions": cond("False")}, ""},
		{"no conditions", map[string]any{"phase": "Pending"}, ""},
	}
	for _, tc := range cases {
		if got := PodNotReadySince(pod(tc.status)); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}
