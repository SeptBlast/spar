package resources

import (
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/yaml"
)

func load(t *testing.T, name string) *unstructured.Unstructured {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]any{}
	if err := yaml.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return &unstructured.Unstructured{Object: m}
}

// cells maps header name to rendered value for u.
func cells(t *testing.T, gk schema.GroupKind, crd, u *unstructured.Unstructured) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, c := range ColumnsFor(gk, "v1", crd) {
		out[c.Header.Name] = c.Value(u)
	}
	return out
}

func headers(defs []ColumnDef) []ColumnHeader {
	var h []ColumnHeader
	for _, d := range defs {
		h = append(h, d.Header)
	}
	return h
}

func TestPodColumnsCrashLoop(t *testing.T) {
	c := cells(t, schema.GroupKind{Kind: "Pod"}, nil, load(t, "pod_crashloop.yaml"))
	if c["Status"] != "CrashLoopBackOff" || c["Restarts"] != "7" || c["Ready"] != "0/1" || c["Node"] != "node-1" {
		t.Fatalf("%v", c)
	}
}

func TestPodStatusInitWaiting(t *testing.T) {
	u := load(t, "pod_init_waiting.yaml")
	if got := PodPhaseText(u); got != "Init:ImagePullBackOff" {
		t.Fatalf("text %q", got)
	}
	if got := Status(u); got != "error" {
		t.Fatalf("status %q", got)
	}
}

func TestPodTerminating(t *testing.T) {
	u := load(t, "pod_terminating.yaml")
	if PodPhaseText(u) != "Terminating" || Status(u) != "pending" {
		t.Fatalf("%q %q", PodPhaseText(u), Status(u))
	}
}

func TestPodRunningPartialReadyWarns(t *testing.T) {
	if got := Status(load(t, "pod_running_partial.yaml")); got != "warn" {
		t.Fatalf("status %q", got)
	}
}

func TestNodeSchedulingDisabledAndGPUs(t *testing.T) {
	u := load(t, "node_gpu.yaml")
	c := cells(t, schema.GroupKind{Kind: "Node"}, nil, u)
	if c["Status"] != "Ready,SchedulingDisabled" || c["GPUs"] != "8/8" || c["Roles"] != "control-plane,worker" || c["Version"] != "v1.31.2" {
		t.Fatalf("%v", c)
	}
	if Status(u) != "warn" {
		t.Fatalf("status %q", Status(u))
	}
}

func TestDeploymentWarnWhenUnderReplicated(t *testing.T) {
	u := load(t, "deployment_under.yaml")
	c := cells(t, schema.GroupKind{Group: "apps", Kind: "Deployment"}, nil, u)
	if c["Ready"] != "1/3" || c["Up-to-date"] != "3" || c["Available"] != "1" {
		t.Fatalf("%v", c)
	}
	if Status(u) != "warn" {
		t.Fatalf("status %q", Status(u))
	}
}

func TestOtherKindReadyFalseIsError(t *testing.T) {
	u := &unstructured.Unstructured{Object: map[string]any{
		"kind":   "Widget",
		"status": map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "False"}}},
	}}
	if Status(u) != "error" {
		t.Fatal("want error")
	}
}

func TestCRDPrinterColumns(t *testing.T) {
	crd := load(t, "crd_widget.yaml")
	gk := schema.GroupKind{Group: "example.com", Kind: "Widget"}
	defs := ColumnsFor(gk, "v1", crd)
	want := []ColumnHeader{{"Size", "integer"}, {"Phase", "string"}, {"Bad", "string"}, {"Missing", "string"}}
	got := headers(defs)
	if len(got) != len(want) {
		t.Fatalf("headers %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("headers %v", got)
		}
	}
	c := cells(t, gk, crd, load(t, "widget.yaml"))
	if c["Size"] != "5" || c["Phase"] != "Ready" {
		t.Fatalf("%v", c)
	}
}

func TestCRDColumnBadJSONPathIsEmpty(t *testing.T) {
	crd := load(t, "crd_widget.yaml")
	c := cells(t, schema.GroupKind{Group: "example.com", Kind: "Widget"}, crd, load(t, "widget.yaml"))
	if c["Bad"] != "" || c["Missing"] != "" {
		t.Fatalf("%v", c)
	}
}

func TestJobDuration(t *testing.T) {
	old := now
	defer func() { now = old }()
	now = func() time.Time { return time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC) }
	gk := schema.GroupKind{Group: "batch", Kind: "Job"}
	mk := func(st map[string]any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{"status": st}}
	}
	cases := []struct {
		st   map[string]any
		want string
	}{
		{map[string]any{"startTime": "2026-10-20T09:59:15Z", "completionTime": "2026-10-20T10:00:00Z"}, "45s"},
		{map[string]any{"startTime": "2026-10-20T09:56:48Z"}, "3m12s"},
		{map[string]any{"startTime": "2026-10-20T07:55:00Z"}, "2h5m"},
		{map[string]any{}, ""},
	}
	for _, tc := range cases {
		if got := cells(t, gk, nil, mk(tc.st))["Duration"]; got != tc.want {
			t.Errorf("%v: got %q want %q", tc.st, got, tc.want)
		}
	}
}

func TestServicePortsAndCronJob(t *testing.T) {
	svc := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
		"type": "NodePort", "clusterIP": "10.0.0.1",
		"ports": []any{
			map[string]any{"port": int64(80), "protocol": "TCP", "nodePort": int64(30080)},
			map[string]any{"port": int64(443), "protocol": "TCP"},
		},
	}}}
	if got := cells(t, schema.GroupKind{Kind: "Service"}, nil, svc)["Ports"]; got != "80:30080/TCP,443/TCP" {
		t.Fatalf("ports %q", got)
	}
	cj := &unstructured.Unstructured{Object: map[string]any{"status": map[string]any{"lastScheduleTime": "2026-10-20T09:00:00Z"}}}
	if got := cells(t, schema.GroupKind{Group: "batch", Kind: "CronJob"}, nil, cj)["Last Schedule"]; got != "2026-10-20T09:00:00Z" {
		t.Fatalf("last schedule %q", got)
	}
}

func TestSecretHasNoColumns(t *testing.T) {
	if n := len(ColumnsFor(schema.GroupKind{Kind: "Secret"}, "v1", nil)); n != 0 {
		t.Fatalf("%d", n)
	}
}

func TestCRDColumnValueConcurrentSafe(t *testing.T) {
	crd := load(t, "crd_widget.yaml")
	defs := ColumnsFor(schema.GroupKind{Group: "example.com", Kind: "Widget"}, "v1", crd)
	var size ColumnDef
	for _, d := range defs {
		if d.Header.Name == "Size" {
			size = d
		}
	}
	var wg sync.WaitGroup
	errs := make(chan string, 16)
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				n := g*1000 + i
				u := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"size": int64(n)}}}
				if got, want := size.Value(u), strconv.Itoa(n); got != want {
					errs <- got + " != " + want
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}
}
