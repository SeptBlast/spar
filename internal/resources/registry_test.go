package resources

import (
	"errors"
	"slices"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	fakedisc "k8s.io/client-go/discovery/fake"
)

// stubDiscovery wraps the fake (whose ServerPreferredResources always returns
// nil) so tests can supply lists and a partial-failure error.
type stubDiscovery struct {
	*fakedisc.FakeDiscovery
	lists []*metav1.APIResourceList
	err   error
}

func (s *stubDiscovery) ServerPreferredResources() ([]*metav1.APIResourceList, error) {
	return s.lists, s.err
}

func res(name, kind string, namespaced bool, verbs ...string) metav1.APIResource {
	return metav1.APIResource{Name: name, Kind: kind, Namespaced: namespaced, Verbs: verbs}
}

var lw = []string{"get", "list", "watch"}

func TestDiscoverSkipsSubresourcesAndUnwatchable(t *testing.T) {
	d := &stubDiscovery{FakeDiscovery: &fakedisc.FakeDiscovery{}, lists: []*metav1.APIResourceList{
		{GroupVersion: "v1", APIResources: []metav1.APIResource{
			res("pods", "Pod", true, lw...),
			res("pods/log", "Pod", true, lw...),
			res("bindings", "Binding", true, "create"),
			res("componentstatuses", "ComponentStatus", false, "get", "list"),
		}},
	}}
	got, err := Discover(d, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Kind != "Pod" {
		t.Fatalf("got %+v", got)
	}
	want := GVR{Group: "", Version: "v1", Resource: "pods"}
	if got[0].GVR != want || !got[0].Namespaced || got[0].Category != "Workloads" {
		t.Fatalf("bad type %+v", got[0])
	}
}

func TestDiscoverPartialFailureKeepsResolvedGroups(t *testing.T) {
	failed := &discovery.ErrGroupDiscoveryFailed{Groups: map[schema.GroupVersion]error{
		{Group: "metrics.k8s.io", Version: "v1beta1"}: errors.New("down"),
	}}
	d := &stubDiscovery{FakeDiscovery: &fakedisc.FakeDiscovery{}, err: failed, lists: []*metav1.APIResourceList{
		{GroupVersion: "apps/v1", APIResources: []metav1.APIResource{res("deployments", "Deployment", true, lw...)}},
	}}
	got, err := Discover(d, nil)
	if err != nil {
		t.Fatalf("partial failure should be tolerated: %v", err)
	}
	if len(got) != 1 || got[0].GVR.Group != "apps" {
		t.Fatalf("got %+v", got)
	}
}

func TestDiscoverOtherErrorReturned(t *testing.T) {
	d := &stubDiscovery{FakeDiscovery: &fakedisc.FakeDiscovery{}, err: errors.New("boom")}
	if _, err := Discover(d, nil); err == nil {
		t.Fatal("expected error")
	}
}

func TestDiscoverMarksCRDsAndSorts(t *testing.T) {
	crd := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{
			"group": "example.com",
			"names": map[string]any{"kind": "Widget"},
		},
	}}
	d := &stubDiscovery{FakeDiscovery: &fakedisc.FakeDiscovery{}, lists: []*metav1.APIResourceList{
		{GroupVersion: "example.com/v1", APIResources: []metav1.APIResource{res("widgets", "Widget", true, lw...)}},
		{GroupVersion: "v1", APIResources: []metav1.APIResource{
			res("nodes", "Node", false, lw...),
			res("pods", "Pod", true, lw...),
			res("configmaps", "ConfigMap", true, lw...),
		}},
	}}
	got, err := Discover(d, []*unstructured.Unstructured{crd})
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, r := range got {
		kinds = append(kinds, r.Kind)
	}
	want := []string{"Pod", "ConfigMap", "Node", "Widget"}
	if len(kinds) != len(want) {
		t.Fatalf("kinds %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("order %v, want %v", kinds, want)
		}
	}
	if got[3].Category != "Custom Resources" {
		t.Fatalf("category %q", got[3].Category)
	}
}

func TestCategoryMapping(t *testing.T) {
	tests := []struct {
		group, kind string
		crd         bool
		want        string
	}{
		{"", "Pod", false, "Workloads"},
		{"apps", "Deployment", false, "Workloads"},
		{"", "ConfigMap", false, "Config"},
		{"networking.k8s.io", "Ingress", false, "Network"},
		{"", "PersistentVolumeClaim", false, "Storage"},
		{"rbac.authorization.k8s.io", "Role", false, "Access Control"},
		{"", "Node", false, "Cluster"},
		{"example.com", "Widget", true, "Custom Resources"},
		{"", "Pod", true, "Custom Resources"},
		{"foo.io", "Thing", false, "Other"},
	}
	for _, tt := range tests {
		if got := Category(tt.group, tt.kind, tt.crd); got != tt.want {
			t.Errorf("Category(%q,%q,%v)=%q want %q", tt.group, tt.kind, tt.crd, got, tt.want)
		}
	}
}

// TestCategoryDRAAndGatewayAPI: Kubernetes DRA (resource.k8s.io) is Device
// Resources and Gateway API is Network, even though Gateway API kinds are
// served by CRDs.
func TestCategoryDRAAndGatewayAPI(t *testing.T) {
	tests := []struct {
		group, kind string
		crd         bool
		want        string
	}{
		{"resource.k8s.io", "DeviceClass", false, "Device Resources"},
		{"resource.k8s.io", "ResourceSlice", false, "Device Resources"},
		{"resource.k8s.io", "ResourceClaim", false, "Device Resources"},
		{"resource.k8s.io", "ResourceClaimTemplate", false, "Device Resources"},
		{"gateway.networking.k8s.io", "Gateway", true, "Network"},
		{"gateway.networking.k8s.io", "HTTPRoute", true, "Network"},
		{"gateway.networking.k8s.io", "GatewayClass", false, "Network"},
		{"example.com", "ResourceClaim", true, "Custom Resources"},
	}
	for _, tt := range tests {
		if got := Category(tt.group, tt.kind, tt.crd); got != tt.want {
			t.Errorf("Category(%q,%q,%v)=%q want %q", tt.group, tt.kind, tt.crd, got, tt.want)
		}
	}
	i, j := slices.Index(categoryOrder, CatStorage), slices.Index(categoryOrder, CatDevice)
	if i < 0 || j != i+1 {
		t.Errorf("categoryOrder %v: Device Resources must follow Storage", categoryOrder)
	}
}

func TestGVRSchemaRoundTrip(t *testing.T) {
	g := GVR{Group: "apps", Version: "v1", Resource: "deployments"}
	if FromSchema(g.ToSchema()) != g {
		t.Fatal("round trip mismatch")
	}
}

func TestDiscoverAttachesColumns(t *testing.T) {
	d := &stubDiscovery{FakeDiscovery: &fakedisc.FakeDiscovery{}, lists: []*metav1.APIResourceList{
		{GroupVersion: "v1", APIResources: []metav1.APIResource{
			res("pods", "Pod", true, lw...),
			res("secrets", "Secret", true, lw...),
		}},
	}}
	got, err := Discover(d, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	var pod, secret ResourceType
	for _, r := range got {
		switch r.Kind {
		case "Pod":
			pod = r
		case "Secret":
			secret = r
		}
	}
	want := []string{"Ready", "Status", "Restarts", "GPUs", "Node", "QoS", "Controlled By"}
	if len(pod.Columns) != len(want) {
		t.Fatalf("pod columns %+v", pod.Columns)
	}
	for i, w := range want {
		if pod.Columns[i].Name != w {
			t.Fatalf("pod columns %+v", pod.Columns)
		}
	}
	if secret.Columns == nil || len(secret.Columns) != 0 {
		t.Fatalf("secret columns must be empty non-nil, got %#v", secret.Columns)
	}
}
