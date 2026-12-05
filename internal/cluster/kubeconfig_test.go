package cluster

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/SeptBlast/spar/internal/apierr"
)

func ids(cs []Context) []string {
	out := []string{}
	for _, c := range cs {
		out = append(out, c.ID)
	}
	return out
}

func TestLoadContextsDedupesIDs(t *testing.T) {
	cs, errs := LoadContexts([]string{"testdata/a.yaml", "testdata/b.yaml"})
	if len(errs) != 0 {
		t.Fatalf("errs: %+v", errs)
	}
	if got, want := ids(cs), []string{"dev", "prod", "dev@b.yaml"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
	dev := cs[0]
	if dev.Name != "dev" || dev.Server != "https://127.0.0.1:6443" || dev.Namespace != "team-a" || dev.User != "tok" || dev.ClusterName != "6443-cluster" {
		t.Fatalf("unexpected %+v", dev)
	}
	if cs[2].Name != "dev" || cs[2].Server != "https://127.0.0.1:6444" {
		t.Fatalf("unexpected %+v", cs[2])
	}
}

func TestLoadContextsDedupesSameBasename(t *testing.T) {
	d := t.TempDir()
	var paths []string
	for _, sub := range []string{"x", "y", "z"} {
		p := filepath.Join(d, sub, "a.yaml")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile("testdata/b.yaml")
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	cs, _ := LoadContexts(paths)
	if got, want := ids(cs), []string{"dev", "dev@a.yaml", "dev@a.yaml#2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
}

func TestLoadContextsExpandsFolderSkipsHidden(t *testing.T) {
	cs, errs := LoadContexts([]string{"testdata/folder"})
	if len(errs) != 0 {
		t.Fatalf("errs: %+v", errs)
	}
	if got, want := ids(cs), []string{"stage"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
}

func TestLoadContextsMalformedIsSourceErrorOnly(t *testing.T) {
	cs, errs := LoadContexts([]string{"testdata/bad.yaml", "testdata/a.yaml"})
	if len(errs) != 1 || errs[0].Err.Code != apierr.Invalid || errs[0].Path != "testdata/bad.yaml" {
		t.Fatalf("errs = %+v", errs)
	}
	if got, want := ids(cs), []string{"dev", "prod"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
}

func TestLoadContextsMissingPathIsNotFound(t *testing.T) {
	_, errs := LoadContexts([]string{"testdata/nope.yaml"})
	if len(errs) != 1 || errs[0].Err.Code != apierr.NotFound {
		t.Fatalf("errs = %+v", errs)
	}
}

func TestDefaultSourcesHonoursKUBECONFIG(t *testing.T) {
	sep := string(os.PathListSeparator)
	t.Setenv("KUBECONFIG", "/a"+sep+"/b")
	if got, want := DefaultSources(), []string{"/a", "/b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	t.Setenv("KUBECONFIG", "")
	t.Setenv("HOME", "/home/x")
	if got := DefaultSources(); len(got) != 1 || got[0] != filepath.Join("/home/x", ".kube", "config") {
		t.Fatalf("got %v", got)
	}
}

func TestRESTConfigForUsesOriginalName(t *testing.T) {
	cs, _ := LoadContexts([]string{"testdata/a.yaml", "testdata/b.yaml"})
	cfg, err := RESTConfigFor(cs[2])
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "https://127.0.0.1:6444" || cfg.BearerToken != "fake-token" {
		t.Fatalf("cfg = %+v", cfg)
	}
}
