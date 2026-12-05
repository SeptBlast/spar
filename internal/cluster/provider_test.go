package cluster

import (
	"testing"

	"github.com/SeptBlast/spar/internal/config"
)

func TestDetectProvider(t *testing.T) {
	cases := []struct {
		name, server, ctx, want string
	}{
		{"rancher proxied eks is generic", "https://rancher.example.com/k8s/clusters/c-m-abc123", "prod-eks", ProviderGeneric},
		{"gke private raw ip", "https://172.16.0.2", "gke_proj_us-central1_private", ProviderGKE},
		{"eks arn context", "https://ABCDEF.gr7.ap-south-1.eks.amazonaws.com", "arn:aws:eks:ap-south-1:123456789012:cluster/prod-uat", ProviderEKS},
		{"eks arn only", "https://10.0.0.1", "arn:aws:eks:us-east-1:1:cluster/x", ProviderEKS},
		{"eks govcloud arn", "https://10.0.0.1", "arn:aws-us-gov:eks:us-gov-west-1:1:cluster/x", ProviderEKS},
		{"eks server host", "https://ABCDEF.yl4.us-west-2.eks.amazonaws.com", "prod", ProviderEKS},
		{"eks server host with port", "https://ABCDEF.yl4.us-west-2.eks.amazonaws.com:443", "prod", ProviderEKS},
		{"gke context prefix", "https://34.1.2.3", "gke_my-project_us-central1-a_main", ProviderGKE},
		{"gke dns endpoint", "https://gke-abc123.us-central1.gke.goog", "main", ProviderGKE},
		{"aks server host", "https://myaks-dns-1a2b3c.hcp.westeurope.azmk8s.io:443", "myaks", ProviderAKS},
		{"aks private host", "https://myaks-priv.privatelink.eastus.azmk8s.io:443", "myaks", ProviderAKS},
		{"rke2 is generic", "https://10.20.0.10:6443", "ss-inw03-nvcf-cluster", ProviderGeneric},
		{"k3s is generic", "https://127.0.0.1:6443", "default", ProviderGeneric},
		{"lookalike host is generic", "https://eks.amazonaws.com.evil.example", "dev", ProviderGeneric},
		{"empty", "", "", ProviderGeneric},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := DetectProvider(c.server, c.ctx); got != c.want {
				t.Fatalf("DetectProvider(%q, %q) = %q, want %q", c.server, c.ctx, got, c.want)
			}
		})
	}
}

// update-kubeconfig --alias renames the context but keeps the ARN as the
// kubeconfig cluster name.
func TestDetectProviderFromClusterName(t *testing.T) {
	if got := DetectProviderFor(Context{Name: "uat", ClusterName: "arn:aws:eks:ap-south-1:1:cluster/uat", Server: "https://10.0.0.1"}); got != ProviderEKS {
		t.Fatalf("aliased EKS = %q", got)
	}
	if got := DetectProviderFor(Context{Name: "main", ClusterName: "gke_p_z_main", Server: "https://10.0.0.2"}); got != ProviderGKE {
		t.Fatalf("aliased GKE = %q", got)
	}
	if got := DetectProviderFor(Context{Name: "x", ClusterName: "x", Server: "https://10.0.0.3:6443"}); got != ProviderGeneric {
		t.Fatalf("generic = %q", got)
	}
}

func TestInfoCarriesProviderAndSource(t *testing.T) {
	m := NewManager(&config.Config{}, []string{"testdata/a.yaml", "testdata/folder"}, nil, ManagerOptions{})
	defer m.Close()
	got := map[string]Info{}
	for _, i := range m.List() {
		got[i.ID] = i
	}
	if i := got["dev"]; i.Source != "testdata/a.yaml" || i.Provider != ProviderGeneric {
		t.Fatalf("dev = %+v", i)
	}
	// A context from a folder source reports the folder, not the file.
	if i := got["stage"]; i.Source != "testdata/folder" || i.File == "testdata/folder" {
		t.Fatalf("stage = %+v", i)
	}
}

func TestManagerHotbarPersistsAndRollsBack(t *testing.T) {
	cfg := &config.Config{Hotbar: []string{"gone"}}
	m := NewManager(cfg, []string{"testdata/a.yaml"}, nil, ManagerOptions{})
	defer m.Close()

	var saved []string
	err := m.SetHotbar([]string{"prod", "dev", "prod", "", "gone"}, func(c *config.Config) error {
		saved = append([]string(nil), c.Hotbar...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Duplicates and empty IDs are dropped; unknown IDs are kept (hidden by the UI).
	want := []string{"prod", "dev", "gone"}
	if !equal(saved, want) || !equal(m.Hotbar(), want) {
		t.Fatalf("saved %v, hotbar %v, want %v", saved, m.Hotbar(), want)
	}

	err = m.SetHotbar([]string{"dev"}, func(*config.Config) error { return errSave })
	if err != errSave {
		t.Fatalf("err = %v", err)
	}
	if !equal(m.Hotbar(), want) {
		t.Fatalf("not rolled back: %v", m.Hotbar())
	}

	// The returned slice is a copy.
	h := m.Hotbar()
	h[0] = "mutated"
	if m.Hotbar()[0] != "prod" {
		t.Fatal("Hotbar leaked internal slice")
	}
}

type saveErr struct{}

func (saveErr) Error() string { return "disk full" }

var errSave error = saveErr{}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
