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

// bootstrapWith starts a Core over a config.yaml with the given content plus
// one kubeconfig holding the context "solo". Nothing connects.
func bootstrapWith(t *testing.T, content string) (c *Core, dir, kubeconfig string) {
	t.Helper()
	dir = t.TempDir()
	t.Setenv("SPAR_HOME", dir)
	kubeconfig = filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(kubeconfig, []byte(`apiVersion: v1
kind: Config
clusters: [{name: x, cluster: {server: "https://x"}}]
users: [{name: u, user: {token: t}}]
contexts: [{name: solo, context: {cluster: x, user: u}}]
`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yaml"),
		[]byte("kubeconfigs: ["+kubeconfig+"]\n"+content), 0o600))
	c, shutdown, err := Bootstrap(context.Background(), nil, Options{Confirm: func(string, string) bool {
		t.Error("unexpected confirmation dialog")
		return false
	}})
	require.NoError(t, err)
	t.Cleanup(shutdown)
	return c, dir, kubeconfig
}

func TestNewerConfigRefusesEveryChange(t *testing.T) {
	ctx := context.Background()
	c, dir, kubeconfig := bootstrapWith(t, "version: 9\nclusters:\n  solo: {readOnly: true}\n")
	path := filepath.Join(dir, "config.yaml")
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	kubeBefore, err := os.ReadFile(kubeconfig)
	require.NoError(t, err)

	s, err := c.GetSettings(ctx)
	require.NoError(t, err)
	require.Len(t, s.ConfigWarnings, 1)
	assert.Contains(t, s.ConfigWarnings[0], "newer Spar (v9)")

	s.Clusters = nil // would clear the guard: refused without asking
	for name, err := range map[string]error{
		"SaveSettings":   c.SaveSettings(ctx, s),
		"SetClusterTags": c.SetClusterTags(ctx, "solo", config.ClusterTags{ReadOnly: true, Color: "red"}),
		"SetHotbar":      c.SetHotbar(ctx, []string{"solo"}),
		"RenameContext":  c.RenameContext(ctx, kubeconfig, "solo", "other"),
	} {
		require.Error(t, err, name)
		assert.Equal(t, apierr.Invalid, apierr.As(err).Code, name)
	}

	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
	kubeAfter, err := os.ReadFile(kubeconfig)
	require.NoError(t, err)
	assert.Equal(t, string(kubeBefore), string(kubeAfter))
	got, err := c.GetSettings(ctx)
	require.NoError(t, err)
	assert.True(t, got.Clusters["solo"].ReadOnly)
	assert.Empty(t, got.Hotbar)
}

func TestTildeSourcesLoadAndKeepTheirSpelling(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("HOME", home)
	require.NoError(t, os.WriteFile(filepath.Join(home, "kc"), []byte(`apiVersion: v1
kind: Config
clusters: [{name: h, cluster: {server: "https://h"}}]
users: [{name: u, user: {token: t}}]
contexts: [{name: athome, context: {cluster: h, user: u}}]
`), 0o600))
	dir := t.TempDir()
	t.Setenv("SPAR_HOME", dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yaml"),
		[]byte("kubeconfigs: [~/kc, $HOME/kc]\n"), 0o600))
	c, shutdown, err := Bootstrap(ctx, nil, Options{Confirm: func(string, string) bool {
		t.Error("an unchanged source needs no confirmation")
		return false
	}})
	require.NoError(t, err)
	t.Cleanup(shutdown)

	infos, err := c.ListClusters(ctx)
	require.NoError(t, err)
	require.Len(t, infos, 1)
	assert.Equal(t, "athome", infos[0].Name)
	files, err := c.ListKubeconfigFiles(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(home, "kc")}, files, "environment variables are not expanded")

	require.NoError(t, c.SetHotbar(ctx, []string{"athome"}))
	saved, err := config.Load(dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"~/kc", "$HOME/kc"}, saved.Kubeconfigs)

	s, err := c.GetSettings(ctx)
	require.NoError(t, err)
	s.KubeconfigSources = []string{"~/kc"} // drops the entry that is not a path
	require.NoError(t, c.SaveSettings(ctx, s))
	saved, err = config.Load(dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"~/kc"}, saved.Kubeconfigs)
}

func TestSettingsReportAndResolveConfigWarnings(t *testing.T) {
	ctx := context.Background()
	c, _, _ := bootstrapWith(t, "logBuferLines: 2000\n")
	s, err := c.GetSettings(ctx)
	require.NoError(t, err)
	require.Len(t, s.ConfigWarnings, 1)
	assert.Contains(t, s.ConfigWarnings[0], "did you mean logBufferLines?")

	require.NoError(t, c.SaveSettings(ctx, s))
	s, err = c.GetSettings(ctx)
	require.NoError(t, err)
	assert.Empty(t, s.ConfigWarnings)
}
