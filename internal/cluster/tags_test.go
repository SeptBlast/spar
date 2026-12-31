package cluster

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/config"
)

const unused = "https://127.0.0.1:1"

// byFile returns the listed cluster loaded from file.
func byFile(t *testing.T, m *Manager, file string) Info {
	t.Helper()
	for _, i := range m.List() {
		if i.File == file {
			return i
		}
	}
	t.Fatalf("no cluster from %s in %+v", file, m.List())
	return Info{}
}

// saved loads a Config that persists to a temp directory, as Bootstrap's does.
func saved(t *testing.T) (*config.Config, string) {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Load(dir)
	require.NoError(t, err)
	return cfg, dir
}

func TestTagsStayWithTheirFileWhenIDsShift(t *testing.T) {
	a := writeKubeconfig(t, "prod", unused, tokenUser)
	b := writeKubeconfig(t, "prod", unused, tokenUser)
	cfg, dir := saved(t)
	m := NewManager(cfg, []string{a, b}, nil, ManagerOptions{})
	t.Cleanup(m.Close)
	id := byFile(t, m, b).ID
	_, found, err := m.SetTags(id, config.ClusterTags{ReadOnly: true}, func(c *config.Config) error { return c.Save(dir) })
	require.True(t, found)
	require.NoError(t, err)

	check := func(t *testing.T, m *Manager) {
		t.Helper()
		got := byFile(t, m, b)
		assert.Equal(t, config.ClusterTags{ReadOnly: true}, got.Tags)
		assert.Equal(t, config.ClusterTags{ReadOnly: true}, m.Tags(got.ID))
		assert.Equal(t, config.ClusterTags{ReadOnly: true}, m.Config().Clusters[got.ID], "settings are keyed by current ID")
		other := byFile(t, m, a)
		assert.Equal(t, config.ClusterTags{}, other.Tags)
		assert.Equal(t, config.ClusterTags{}, m.Tags(other.ID))
	}

	t.Run("reorder in process", func(t *testing.T) {
		m.SetSources([]string{b, a})
		check(t, m)
	})
	// A restart assigns IDs by load order again: b now takes "prod".
	for name, sources := range map[string][]string{"restart": {a, b}, "restart reordered": {b, a}} {
		t.Run(name, func(t *testing.T) {
			cfg, err := config.Load(dir)
			require.NoError(t, err)
			m := NewManager(cfg, sources, nil, ManagerOptions{})
			t.Cleanup(m.Close)
			check(t, m)
		})
	}
}

func TestNewSameNamedContextTakesNeitherIDNorTags(t *testing.T) {
	folder := t.TempDir()
	move := func(from, name string) string {
		to := filepath.Join(folder, name)
		require.NoError(t, os.Rename(from, to))
		return to
	}
	b := move(writeKubeconfig(t, "prod", unused, tokenUser), "b.yaml")
	cfg := &config.Config{}
	cfg.SetTags("prod", config.ClusterTags{Production: true}) // legacy entry: binds to b
	m := NewManager(cfg, []string{folder}, nil, ManagerOptions{})
	t.Cleanup(m.Close)
	require.Equal(t, "prod", byFile(t, m, b).ID)

	a := move(writeKubeconfig(t, "prod", unused, tokenUser), "a.yaml")
	m.Reload()
	assert.Equal(t, "prod", byFile(t, m, b).ID, "a known context keeps its ID")
	assert.True(t, byFile(t, m, b).Tags.Production)
	assert.Equal(t, config.ClusterTags{}, byFile(t, m, a).Tags)

	// While b is gone its tags are kept for it, even as a takes over "prod"
	// after a restart and gets tags of its own.
	away := filepath.Join(t.TempDir(), "b.yaml")
	require.NoError(t, os.Rename(b, away))
	restarted := NewManager(m.cfg, []string{folder}, nil, ManagerOptions{})
	t.Cleanup(restarted.Close)
	require.Equal(t, "prod", byFile(t, restarted, a).ID)
	assert.Equal(t, config.ClusterTags{}, restarted.Tags("prod"))
	_, _, err := restarted.SetTags("prod", config.ClusterTags{Color: "red"}, nil)
	require.NoError(t, err)

	require.NoError(t, os.Rename(away, b))
	restarted.Reload()
	assert.Equal(t, config.ClusterTags{Production: true}, byFile(t, restarted, b).Tags)
	assert.Equal(t, config.ClusterTags{Color: "red"}, byFile(t, restarted, a).Tags)
}

func TestUpdateConfigKeepsTagsWithTheirContext(t *testing.T) {
	a := writeKubeconfig(t, "a", unused, tokenUser)
	b := writeKubeconfig(t, "b", unused, tokenUser)
	m := NewManager(&config.Config{}, []string{a, b}, nil, ManagerOptions{})
	t.Cleanup(m.Close)
	next := m.Config()
	// Read while b's context had the ID "a": it stays with b's context.
	next.SetTags("a", config.ClusterTags{Production: true, File: b, Context: "b"})
	require.NoError(t, m.UpdateConfig(next, nil))
	assert.False(t, m.Tags("a").Production)
	assert.True(t, m.Tags("b").Production)

	// An entry without a binding takes the context holding its ID, and
	// leaving an entry out does not remove it.
	next = &config.Config{}
	next.SetTags("a", config.ClusterTags{ReadOnly: true})
	require.NoError(t, m.UpdateConfig(next, nil))
	assert.True(t, m.Tags("a").ReadOnly)
	assert.True(t, m.Tags("b").Production)

	// A round trip through Config keeps the binding of an unloaded context.
	m.SetSources([]string{b})
	require.NoError(t, m.UpdateConfig(m.Config(), nil))
	m.SetSources([]string{a, b})
	assert.True(t, m.Tags("a").ReadOnly)
}

// A guard carried to a context goes to its entry in effect, not to a leftover
// of it. BindTags picked by map order, so one run proves nothing.
func TestBindTagsWritesTheEntryInEffect(t *testing.T) {
	p := writeKubeconfig(t, "a", unused, tokenUser)
	for range 64 {
		// Loading moves the first to the ID "a" and keeps the second.
		cfg := &config.Config{Clusters: map[string]config.ClusterTags{
			"bbb": {File: p, Context: "a"},
			"ccc": {File: p, Context: "a", Color: "red"},
		}}
		m := NewManager(cfg, []string{p}, nil, ManagerOptions{})
		require.NoError(t, m.BindTags(p, "a", config.ClusterTags{ReadOnly: true}, nil))
		got := m.Tags("a").ReadOnly
		m.Close()
		require.True(t, got)
	}
}

func TestFileListedTwiceIsOneContext(t *testing.T) {
	p := writeKubeconfig(t, "a", unused, tokenUser)
	m := NewManager(&config.Config{}, []string{p, filepath.Dir(p)}, nil, ManagerOptions{})
	t.Cleanup(m.Close)
	assert.Equal(t, []string{"a"}, names(m))
}

func TestRenameContextKeepsTagsAndHotbar(t *testing.T) {
	first := writeKubeconfig(t, "prod", unused, tokenUser)
	p := writeKubeconfig(t, "prod", unused, tokenUser)
	cfg, dir := saved(t)
	m := NewManager(cfg, []string{first, p}, nil, ManagerOptions{})
	t.Cleanup(m.Close)
	old := byFile(t, m, p).ID
	want := config.ClusterTags{ReadOnly: true, Production: true}
	_, _, err := m.SetTags(old, want, nil)
	require.NoError(t, err)
	require.NoError(t, m.SetHotbar([]string{"prod", old}, nil))

	require.NoError(t, m.RenameContext(p, "prod", "live"))
	assert.Equal(t, "live", byFile(t, m, p).ID)
	assert.Equal(t, want, byFile(t, m, p).Tags)
	assert.Equal(t, config.ClusterTags{}, byFile(t, m, first).Tags)
	assert.Equal(t, []string{"prod", "live"}, m.Hotbar())

	loaded, err := config.Load(dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"prod", "live"}, loaded.Hotbar)
	restarted := NewManager(loaded, []string{first, p}, nil, ManagerOptions{})
	t.Cleanup(restarted.Close)
	assert.Equal(t, want, byFile(t, restarted, p).Tags, "the rename is saved")
}

func TestDeleteContextKeepsItsTagEntry(t *testing.T) {
	p := writeKubeconfig(t, "a", unused, tokenUser)
	appendContext(t, p, "b")
	before, err := os.ReadFile(p)
	require.NoError(t, err)
	m := NewManager(&config.Config{}, []string{p}, nil, ManagerOptions{})
	t.Cleanup(m.Close)
	_, _, err = m.SetTags("a", config.ClusterTags{ReadOnly: true}, nil)
	require.NoError(t, err)

	require.NoError(t, m.DeleteContext(p, "a"))
	assert.Equal(t, config.ClusterTags{}, m.Tags("b"))
	require.NoError(t, m.WriteKubeconfig(p, string(before))) // restored
	assert.True(t, m.Tags("a").ReadOnly)
}

// Entries whose paths differ only in spelling are one context's: a caller
// that sends the stored ones back is not refused.
func TestEntriesForOnePathSpeltTwoWaysAreOne(t *testing.T) {
	p := writeKubeconfig(t, "a", unused, tokenUser)
	other := writeKubeconfig(t, "other", unused, tokenUser)
	dirty := filepath.Dir(p) + "//" + filepath.Base(p)
	cfg := &config.Config{Clusters: map[string]config.ClusterTags{
		"zzz": {File: p, Context: "a", Production: true},
		"0":   {File: dirty, Context: "a", Color: "red"},
	}}
	m := NewManager(cfg, []string{p}, nil, ManagerOptions{})
	t.Cleanup(m.Close)
	want := map[string]config.ClusterTags{"a": {File: p, Context: "a", Production: true}}

	assert.Equal(t, want, m.BoundTags())
	next := m.Config()
	next.Clusters = m.BoundTags()
	require.NoError(t, m.UpdateConfig(next, nil))

	cfg.Clusters = map[string]config.ClusterTags{
		"a": {File: p, Context: "a", Production: true},
		"0": {File: dirty, Context: "a", Color: "red"},
	}
	unloaded := NewManager(cfg, []string{other}, nil, ManagerOptions{})
	t.Cleanup(unloaded.Close)
	assert.Equal(t, want, unloaded.BoundTags(), "the entry spelt as bindings are, though its key sorts later")
}
