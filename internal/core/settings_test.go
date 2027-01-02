package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
)

func clusterNames(t *testing.T, f *fixture) []string {
	t.Helper()
	infos, err := f.core.ListClusters(context.Background())
	require.NoError(t, err)
	var out []string
	for _, i := range infos {
		out = append(out, i.Name)
	}
	return out
}

func TestGetSettingsDefaults(t *testing.T) {
	f := newFixtureWith(t, false)
	s, err := f.core.GetSettings(context.Background())
	require.NoError(t, err)
	assert.Equal(t, DefaultInformerGraceSeconds, s.InformerGraceSeconds)
	assert.Equal(t, DefaultLogBufferLines, s.LogBufferLines)
	assert.Equal(t, DefaultMetricsPollSeconds, s.MetricsPollSeconds)
	assert.True(t, s.Clusters["prod"].Production)
	assert.NotEmpty(t, s.DefaultSources)
}

func TestSaveSettingsAppliesSourcesLive(t *testing.T) {
	ctx := context.Background()
	f := newFixtureWith(t, false)
	other := filepath.Join(t.TempDir(), "other.yaml")
	require.NoError(t, os.WriteFile(other, []byte(`apiVersion: v1
kind: Config
clusters: [{name: x, cluster: {server: "https://x"}}]
users: [{name: u, user: {token: t}}]
contexts: [{name: solo, context: {cluster: x, user: u}}]
`), 0o600))

	s, err := f.core.GetSettings(ctx)
	require.NoError(t, err)
	s.KubeconfigSources = []string{other}
	s.InformerGraceSeconds = 120
	s.Hotbar = []string{"solo"}
	require.NoError(t, f.core.SaveSettings(ctx, s))

	assert.Equal(t, []string{"solo"}, clusterNames(t, f), "sources applied without a restart")
	got, err := f.core.GetSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{other}, got.KubeconfigSources)
	assert.Equal(t, 120, got.InformerGraceSeconds)

	saved, err := config.Load(f.dir)
	require.NoError(t, err)
	assert.Equal(t, []string{other}, saved.Kubeconfigs)
	assert.Equal(t, []string{"solo"}, saved.Hotbar)
	assert.Equal(t, 120, saved.InformerGraceSeconds)
	st, err := os.Stat(filepath.Join(f.dir, "config.yaml"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())
}

func TestSaveSettingsValidates(t *testing.T) {
	ctx := context.Background()
	f := newFixtureWith(t, false)
	base, err := f.core.GetSettings(ctx)
	require.NoError(t, err)
	for name, mut := range map[string]func(*Settings){
		"relative source": func(s *Settings) { s.KubeconfigSources = []string{"kube/config"} },
		"empty source":    func(s *Settings) { s.KubeconfigSources = []string{" "} },
		"grace too low":   func(s *Settings) { s.InformerGraceSeconds = 1 },
		"log lines high":  func(s *Settings) { s.LogBufferLines = 50_000_000 },
		"poll too fast":   func(s *Settings) { s.MetricsPollSeconds = 1 },
	} {
		s := base
		mut(&s)
		assert.Equal(t, apierr.Invalid, codeOf(t, f.core.SaveSettings(ctx, s)), name)
	}
	_, err = os.Stat(filepath.Join(f.dir, "config.yaml"))
	assert.True(t, os.IsNotExist(err), "refused saves write nothing")
}

func TestKubeconfigWriteAudited(t *testing.T) {
	ctx := context.Background()
	f := newFixtureWith(t, false)
	files, err := f.core.ListKubeconfigFiles(ctx)
	require.NoError(t, err)
	require.Len(t, files, 1)
	kc := files[0]

	content, err := f.core.ReadKubeconfig(ctx, kc)
	require.NoError(t, err)
	require.NoError(t, f.core.WriteKubeconfig(ctx, kc, content))
	assert.Equal(t, apierr.Invalid, codeOf(t, f.core.WriteKubeconfig(ctx, kc, "contexts: [")))
	assert.Equal(t, apierr.Forbidden, codeOf(t, f.core.WriteKubeconfig(ctx, "/etc/passwd", content)))
	require.NoError(t, f.core.RenameContext(ctx, kc, "dev", "development"))
	require.NoError(t, f.core.SetContextNamespace(ctx, kc, "development", "team"))
	require.NoError(t, f.core.DeleteContext(ctx, kc, "development"))

	var results []string
	for _, e := range f.audit.all() {
		require.Equal(t, "kubeconfig-write", e.Verb)
		assert.Equal(t, "kubeconfig", e.Resource)
		results = append(results, e.Result)
	}
	assert.Equal(t, []string{"ok", "error", "error", "ok", "ok", "ok"}, results)
	assert.Equal(t, "/etc/passwd", f.audit.all()[2].Name)
	assert.NotContains(t, clusterNames(t, f), "dev")
}

// ConfigPath names the file in use, with the home directory as "~".
func TestGetSettingsConfigPath(t *testing.T) {
	f := newFixtureWith(t, false)
	for name, tc := range map[string]struct{ home, want string }{
		"under home":   {filepath.Dir(f.dir), "~/" + filepath.Base(f.dir) + "/config.yaml"},
		"outside home": {t.TempDir(), filepath.Join(f.dir, "config.yaml")},
	} {
		t.Setenv("HOME", tc.home)
		s, err := f.core.GetSettings(context.Background())
		require.NoError(t, err)
		assert.Equal(t, tc.want, s.ConfigPath, name)
	}
}
