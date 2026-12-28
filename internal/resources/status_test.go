package resources

import (
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/yaml"
)

func parse(t *testing.T, doc string) *unstructured.Unstructured {
	t.Helper()
	m := map[string]any{}
	if err := yaml.Unmarshal([]byte(doc), &m); err != nil {
		t.Fatal(err)
	}
	return &unstructured.Unstructured{Object: m}
}

func TestNativeSidecarPodStatus(t *testing.T) {
	const head = `
kind: Pod
spec:
  initContainers: [{name: proxy, restartPolicy: Always}, {name: setup}]
  containers: [{name: app}]
status:
`
	tests := []struct {
		name, status, text, class, ready string
	}{
		{
			name: "running with started sidecar",
			status: `
  phase: Running
  initContainerStatuses:
  - {name: proxy, started: true, ready: true, state: {running: {}}}
  - {name: setup, state: {terminated: {exitCode: 0, reason: Completed}}}
  containerStatuses: [{name: app, ready: true, state: {running: {}}}]`,
			text: "Running", class: StatusOK, ready: "2/2",
		},
		{
			name: "unready sidecar",
			status: `
  phase: Running
  initContainerStatuses:
  - {name: proxy, started: true, ready: false, state: {running: {}}}
  - {name: setup, state: {terminated: {exitCode: 0}}}
  containerStatuses: [{name: app, ready: true, state: {running: {}}}]`,
			text: "Running", class: StatusWarn, ready: "1/2",
		},
		{
			name: "sidecar not yet started",
			status: `
  phase: Pending
  initContainerStatuses:
  - {name: proxy, started: false, state: {running: {}}}
  - {name: setup, state: {waiting: {reason: PodInitializing}}}
  containerStatuses: [{name: app, state: {waiting: {reason: PodInitializing}}}]`,
			text: "Init:0/2", class: StatusPending, ready: "0/2",
		},
		{
			name: "init container after sidecar still running",
			status: `
  phase: Pending
  initContainerStatuses:
  - {name: proxy, started: true, ready: true, state: {running: {}}}
  - {name: setup, state: {running: {}}}
  containerStatuses: [{name: app, state: {waiting: {reason: PodInitializing}}}]`,
			text: "Init:1/2", class: StatusPending, ready: "1/2",
		},
		{
			name: "initialized pod with restarting sidecar shows container reason",
			status: `
  phase: Running
  conditions: [{type: Initialized, status: "True"}]
  initContainerStatuses:
  - {name: proxy, started: false, state: {running: {}}}
  - {name: setup, state: {terminated: {exitCode: 0}}}
  containerStatuses: [{name: app, state: {waiting: {reason: CrashLoopBackOff}}}]`,
			text: "CrashLoopBackOff", class: StatusError, ready: "0/2",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			u := parse(t, head+tc.status)
			if got := PodPhaseText(u); got != tc.text {
				t.Errorf("text %q, want %q", got, tc.text)
			}
			if got := Status(u); got != tc.class {
				t.Errorf("status %q, want %q", got, tc.class)
			}
			if got := cells(t, schema.GroupKind{Kind: "Pod"}, nil, u)["Ready"]; got != tc.ready {
				t.Errorf("ready %q, want %q", got, tc.ready)
			}
		})
	}
}

func TestWaitingReasonStatus(t *testing.T) {
	pod := func(reason string, init bool) *unstructured.Unstructured {
		field := "containerStatuses"
		if init {
			field = "initContainerStatuses"
		}
		return &unstructured.Unstructured{Object: map[string]any{
			"kind": "Pod",
			"status": map[string]any{"phase": "Pending", field: []any{
				map[string]any{"name": "c", "state": map[string]any{"waiting": map[string]any{"reason": reason}}},
			}},
		}}
	}
	tests := []struct{ reason, want string }{
		{"CreateContainerError", StatusError},
		{"CreateContainerConfigError", StatusError},
		{"InvalidImageName", StatusError},
		{"RunContainerError", StatusError},
		{"ErrImagePull", StatusError},
		{"ErrImageNeverPull", StatusError},
		{"ImagePullBackOff", StatusError},
		{"CrashLoopBackOff", StatusError},
		{"SomeFutureReason", StatusWarn},
	}
	for _, tc := range tests {
		for _, init := range []bool{false, true} {
			if got := Status(pod(tc.reason, init)); got != tc.want {
				t.Errorf("%s (init %v): %q, want %q", tc.reason, init, got, tc.want)
			}
		}
	}
	if got := Status(pod("ContainerCreating", false)); got != StatusPending {
		t.Errorf("ContainerCreating: %q", got)
	}
}

// A container listed earlier overrides the STATUS text, but a waiting one
// behind it must still colour the row.
func TestWaitingReasonHiddenByStatusText(t *testing.T) {
	u := parse(t, `
kind: Pod
spec: {containers: [{name: a}, {name: b}]}
status:
  phase: Running
  containerStatuses:
  - {name: a, state: {terminated: {exitCode: 0, reason: Completed}}}
  - {name: b, state: {waiting: {reason: RunContainerError}}}
`)
	if got := Status(u); got != StatusError {
		t.Errorf("status %q, want error", got)
	}
}

func TestFailedPodIsErrorForAnyReason(t *testing.T) {
	for _, reason := range []string{"", "NodeAffinity", "OutOfpods", "Evicted", "SomeFutureReason"} {
		u := &unstructured.Unstructured{Object: map[string]any{
			"kind":   "Pod",
			"status": map[string]any{"phase": "Failed", "reason": reason},
		}}
		if got := Status(u); got != StatusError {
			t.Errorf("reason %q: %q, want error", reason, got)
		}
		u.SetDeletionTimestamp(&metav1.Time{Time: time.Unix(1, 0)})
		if got := Status(u); got != StatusError {
			t.Errorf("reason %q, deleting: %q, want error", reason, got)
		}
	}
}

func TestRestartsIncludeNativeSidecars(t *testing.T) {
	u := parse(t, `
kind: Pod
spec:
  initContainers: [{name: proxy, restartPolicy: Always}, {name: setup}]
  containers: [{name: app}]
status:
  phase: Running
  initContainerStatuses:
  - {name: proxy, restartCount: 3, started: true}
  - {name: setup, restartCount: 5, state: {terminated: {exitCode: 0}}}
  containerStatuses: [{name: app, restartCount: 2}]
`)
	if got := cells(t, schema.GroupKind{Kind: "Pod"}, nil, u)["Restarts"]; got != "5" {
		t.Errorf("restarts %q, want 5", got)
	}
}
