package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

func TestHotbarRoundTrip(t *testing.T) {
	dir := t.TempDir()
	c := &Config{Hotbar: []string{"arn:aws:eks:ap-south-1:1:cluster/prod-uat", "gke_p_z_main", "gone"}}
	c.SetTags("prod-01", ClusterTags{Production: true, Color: "oklch(0.6 0.15 200)"})
	if err := c.Save(dir); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "hotbar:") || !strings.Contains(string(b), "color: oklch(0.6 0.15 200)") {
		t.Fatalf("config.yaml lacks hotbar/color keys:\n%s", b)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Hotbar, c.Hotbar) {
		t.Fatalf("hotbar = %v, want %v", got.Hotbar, c.Hotbar)
	}
	if tg := got.Tags("prod-01"); tg.Color != "oklch(0.6 0.15 200)" || !tg.Production {
		t.Fatalf("tags = %+v", tg)
	}
}

func TestDirTightensExistingDirectory(t *testing.T) {
	home := filepath.Join(t.TempDir(), "spar")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SPAR_HOME", home)
	if _, err := Dir(); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(home)
	if err != nil {
		t.Fatal(err)
	}
	if m := st.Mode().Perm(); m != 0o700 {
		t.Fatalf("dir mode = %o", m)
	}
}

func TestPersistWritesWhereLoaded(t *testing.T) {
	dir := t.TempDir()
	c, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	c.SetTags("a", ClusterTags{ReadOnly: true, File: "/k", Context: "a"})
	if err := c.Clone().Persist(); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := (ClusterTags{ReadOnly: true, File: "/k", Context: "a"}); got.Tags("a") != want {
		t.Fatalf("tags = %+v", got.Tags("a"))
	}
}

func TestLoadMetricsSourceKeys(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, fileName), []byte(`version: 1
clusters:
  dev:
    readOnly: false
    production: false
    metrics:
      mode: service
      namespace: monitoring
      service: prometheus-operated
      port: 9090
      scheme: https
      pathPrefix: /prometheus
      url: https://prom.example
      tenant: t1
      auth: basic
      username: u
      caFile: ~/ca.pem
`), 0o600))
	c, err := Load(dir)
	require.NoError(t, err)
	assert.Empty(t, c.Warnings())
	want := MetricsSource{
		Mode: "service", Namespace: "monitoring", Service: "prometheus-operated", Port: "9090", Scheme: "https",
		PathPrefix: "/prometheus", URL: "https://prom.example", Tenant: "t1", Auth: "basic", Username: "u", CAFile: "~/ca.pem",
	}
	assert.Equal(t, want, c.Tags("dev").MetricsSource())

	// A clone shares nothing, and equality is by value.
	clone := c.Clone()
	assert.True(t, clone.Tags("dev").Equal(c.Tags("dev")))
	clone.Clusters["dev"].Metrics.Tenant = "t2"
	assert.Equal(t, "t1", c.Tags("dev").MetricsSource().Tenant)
	assert.False(t, clone.Tags("dev").Equal(c.Tags("dev")))
	assert.False(t, ClusterTags{}.Equal(ClusterTags{Metrics: &MetricsSource{}}))
}

func TestLoadWarnsAboutUnknownMetricsKeys(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, fileName),
		[]byte("version: 1\nclusters:\n  dev:\n    metrics:\n      password: hunter2\n"), 0o600))
	c, err := Load(dir)
	require.NoError(t, err)
	require.Len(t, c.Warnings(), 1)
	assert.Contains(t, c.Warnings()[0], "clusters.dev.metrics.password")
	assert.NotContains(t, c.Warnings()[0], "hunter2")
}

func TestLoadWarnsAboutBadCosts(t *testing.T) {
	for name, costs := range map[string]string{
		"negative": "cpuCoreHour: -1",
		"casing":   "gpuHour: {H100: 1, h100: 2}",
	} {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("version: 1\ncosts:\n  "+costs+"\n"), 0o600))
		c, err := Load(dir)
		require.NoError(t, err)
		require.Len(t, c.Warnings(), 1, name)
		assert.Contains(t, c.Warnings()[0], "costs", name)
	}
}

func TestLoadCosts(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(`version: 1
costs:
  currency: EUR
  cpuCoreHour: 0.04
  memoryGiBHour: 0.005
  gpuHour:
    H100: 2.5
    default: 1
`), 0o600))
	c, err := Load(dir)
	require.NoError(t, err)
	assert.Empty(t, c.Warnings())
	want := &Costs{Currency: "EUR", CPUCoreHour: 0.04, MemoryGiBHour: 0.005, GPUHour: map[string]float64{"H100": 2.5, "default": 1}}
	assert.Equal(t, want, c.Costs)
	clone := c.Clone()
	clone.Costs.GPUHour["H100"] = 9
	assert.InDelta(t, 2.5, c.Costs.GPUHour["H100"], 1e-9, "Clone shares no map")
}

func TestClusterCostsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	c := &Config{Version: Version}
	costs := &Costs{Currency: "EUR", CPUCoreHour: 0.1, GPUHour: map[string]float64{"H100": 3}}
	c.SetTags("dev", ClusterTags{Costs: costs})
	c.SetTags("empty", ClusterTags{Costs: &Costs{}})
	require.NoError(t, c.Save(dir))
	got, err := Load(dir)
	require.NoError(t, err)
	assert.Empty(t, got.Warnings())
	assert.Equal(t, costs, got.Clusters["dev"].Costs)
	assert.Equal(t, &Costs{}, got.Clusters["empty"].Costs, "an empty block still overrides")
}

func TestClusterTagsCostsAreCopiedAndCompared(t *testing.T) {
	tags := ClusterTags{ReadOnly: true, File: "/f", Costs: &Costs{GPUHour: map[string]float64{"H100": 1}}}
	c := &Config{Clusters: map[string]ClusterTags{"dev": tags}}
	for name, copied := range map[string]ClusterTags{"Clone": c.Clone().Clusters["dev"], "Unbound": tags.Unbound()} {
		assert.True(t, copied.Unbound().Equal(tags.Unbound()), name)
		copied.Costs.GPUHour["H100"] = 9
		assert.InDelta(t, 1, tags.Costs.GPUHour["H100"], 1e-9, name)
		assert.False(t, copied.Unbound().Equal(tags.Unbound()), name)
	}
	assert.False(t, ClusterTags{Costs: &Costs{}}.Equal(ClusterTags{}))
	assert.False(t, ClusterTags{ReadOnly: true}.Equal(ClusterTags{}))
}

func TestLoadWarnsAboutBadClusterCosts(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("version: 1\nclusters:\n  dev:\n    costs:\n      cpuCoreHour: -1\n"), 0o600))
	c, err := Load(dir)
	require.NoError(t, err)
	require.Len(t, c.Warnings(), 1)
	assert.Contains(t, c.Warnings()[0], "clusters.dev.costs")
}

func TestLoadWarnsAboutUnknownCostKeys(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(`version: 1
costs:
  cpuCoreHours: 1
  GPUHour: {H100: 1}
clusters:
  dev:
    Costs:
      memoryGibHours: 2
      gpuHour: {anything: 1}
`), 0o600))
	c, err := Load(dir)
	require.NoError(t, err)
	got := strings.Join(c.Warnings(), "\n")
	assert.Contains(t, got, "unknown key costs.cpuCoreHours (did you mean cpuCoreHour?)")
	assert.Contains(t, got, "unknown key costs.GPUHour (did you mean gpuHour?); it is read as gpuHour")
	assert.Contains(t, got, "unknown key clusters.dev.Costs.memoryGibHours (did you mean memoryGiBHour?)")
	assert.NotContains(t, got, "H100")
	assert.NotContains(t, got, "anything")
	assert.Len(t, c.Warnings(), 4, got)
}

func TestCloneEqualsOriginalWithMetricsAndCosts(t *testing.T) {
	c := &Config{Clusters: map[string]ClusterTags{"dev": {
		Metrics: &MetricsSource{Mode: "url", URL: "https://prom.example"},
		Costs:   &Costs{GPUHour: map[string]float64{"H100": 1}},
	}}}
	orig := c.Clusters["dev"]
	for name, copied := range map[string]ClusterTags{"Clone": c.Clone().Clusters["dev"], "Unbound": orig.Unbound()} {
		assert.True(t, copied.Equal(orig), name)
		assert.NotSame(t, orig.Metrics, copied.Metrics, name)
		assert.NotSame(t, orig.Costs, copied.Costs, name)
		copied.Metrics.Tenant = "t"
		assert.False(t, copied.Equal(orig), name)
		assert.Empty(t, orig.Metrics.Tenant, name)
	}
}

// Bindings are compared as absolute clean paths. A hand-written one that is
// not never matched, so it gives way to an entry that names the context so.
func TestLoadNormalisesBoundFiles(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, fileName), []byte(`version: 1
clusters:
  dev: {color: red, file: /k//a, context: dev}
  zzz: {production: true, file: /k/a, context: dev}
  lone: {readOnly: true, file: /k/./b, context: lone}
  half: {color: red, file: /k/c}
  other: {color: red, file: /k//c}
`), 0o600))

	c, err := Load(dir)

	require.NoError(t, err)
	assert.Equal(t, map[string]ClusterTags{
		"zzz":  {Production: true, File: "/k/a", Context: "dev"},
		"lone": {ReadOnly: true, File: "/k/b", Context: "lone"},
		// Without a context a file binds nothing: neither is a duplicate.
		"half":  {Color: "red", File: "/k/c"},
		"other": {Color: "red", File: "/k//c"},
	}, c.Clusters)
	assert.Equal(t, []string{
		`clusters."dev" duplicates the entry for context "dev" in /k/a and is ignored; it is removed on the next save`,
	}, c.Warnings())
}
