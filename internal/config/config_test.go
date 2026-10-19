package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/SeptBlast/spar/internal/apierr"
)

func TestLoadMissingIsEmpty(t *testing.T) {
	c, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Kubeconfigs) != 0 || len(c.Clusters) != 0 {
		t.Fatalf("expected empty config, got %+v", c)
	}
	if got := c.Tags("nope"); got != (ClusterTags{}) {
		t.Fatalf("unknown tags = %+v", got)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	c := &Config{Kubeconfigs: []string{"/a/kubeconfig"}}
	c.SetTags("prod-01", ClusterTags{Production: true, ReadOnly: true})
	if err := c.Save(dir); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if tg := got.Tags("prod-01"); !tg.Production || !tg.ReadOnly {
		t.Fatalf("tags lost: %+v", tg)
	}
	if len(got.Kubeconfigs) != 1 || got.Kubeconfigs[0] != "/a/kubeconfig" {
		t.Fatalf("kubeconfigs lost: %+v", got.Kubeconfigs)
	}
}

func TestSavePermissions(t *testing.T) {
	home := filepath.Join(t.TempDir(), "spar")
	t.Setenv("SPAR_HOME", home)
	dir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	if dir != home {
		t.Fatalf("dir = %q", dir)
	}
	if err := (&Config{}).Save(dir); err != nil {
		t.Fatal(err)
	}
	di, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m := di.Mode().Perm(); m != 0o700 {
		t.Fatalf("dir mode = %o", m)
	}
	fi, err := os.Stat(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if m := fi.Mode().Perm(); m != 0o600 {
		t.Fatalf("file mode = %o", m)
	}
}

func TestLoadMalformedReturnsInvalid(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("kubeconfigs: [unterminated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(dir)
	if err == nil {
		t.Fatal("expected error")
	}
	if e := apierr.As(err); e == nil || e.Code != apierr.Invalid {
		t.Fatalf("err = %v", err)
	}
}
