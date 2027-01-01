package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
)

func writeContexts(t *testing.T, path string, names ...string) {
	t.Helper()
	var b strings.Builder
	b.WriteString("apiVersion: v1\nkind: Config\nclusters: [{name: x, cluster: {server: \"https://x\"}}]\n")
	b.WriteString("users: [{name: u, user: {token: t}}]\ncontexts:\n")
	for _, n := range names {
		fmt.Fprintf(&b, "- {name: %s, context: {cluster: x, user: u}}\n", n)
	}
	require.NoError(t, os.WriteFile(path, []byte(b.String()), 0o600))
}

// twoFiles is a fixture on the kubeconfig files a and b, which have the one
// context aName and bName. Sources are a then b.
func twoFiles(t *testing.T, aName, bName string) (f *fixture, a, b string) {
	t.Helper()
	ctx := context.Background()
	f = newFixtureWith(t, false)
	a, b = filepath.Join(f.dir, "a"), filepath.Join(f.dir, "b")
	writeContexts(t, a, aName)
	writeContexts(t, b, bName)
	s, err := f.core.GetSettings(ctx)
	require.NoError(t, err)
	s.KubeconfigSources = []string{a, b}
	require.NoError(t, f.core.SaveSettings(ctx, s))
	return f, a, b
}

// takeID renames a's context "dev" to "staging" and b's to "dev" outside
// Spar, so b's takes the ID "dev".
func takeID(t *testing.T, f *fixture, a, b string) {
	t.Helper()
	writeContexts(t, a, "staging")
	writeContexts(t, b, "dev")
	f.core.clusters.Reload()
}

// devIsProduction is twoFiles with a's "dev" production.
func devIsProduction(t *testing.T) (f *fixture, a, b string) {
	t.Helper()
	f, a, b = twoFiles(t, "dev", "other")
	require.NoError(t, f.core.SetClusterTags(context.Background(), "dev", config.ClusterTags{Production: true}))
	f.audit.reset()
	return f, a, b
}

func settings(t *testing.T, f *fixture) Settings {
	t.Helper()
	s, err := f.core.GetSettings(context.Background())
	require.NoError(t, err)
	return s
}

// storedFor is the config.yaml entry bound to the context name in file.
func storedFor(t *testing.T, f *fixture, file, name string) (string, config.ClusterTags) {
	t.Helper()
	cfg, err := config.Load(f.dir)
	require.NoError(t, err)
	for k, tags := range cfg.Clusters {
		if tags.File == file && tags.Context == name {
			return k, tags
		}
	}
	return "", config.ClusterTags{}
}

func TestGetSettingsReturnsBindings(t *testing.T) {
	f, a, _ := devIsProduction(t)
	assert.Equal(t, config.ClusterTags{Production: true, File: a, Context: "dev"}, settings(t, f).Clusters["dev"])
}

func TestSaveSettings_AnotherContextTookTheID(t *testing.T) {
	ctx := context.Background()
	f, a, b := devIsProduction(t)
	s := settings(t, f)
	takeID(t, f, a, b)
	// The context that took the ID has settings of its own by now.
	require.NoError(t, f.core.SetClusterTags(ctx, "dev", config.ClusterTags{Color: "red"}))
	f.audit.reset()
	before := len(f.confirms.messages())

	require.NoError(t, f.core.SaveSettings(ctx, s))

	assert.Equal(t, config.ClusterTags{Color: "red"}, f.core.tags("dev"), "b's entry is neither overwritten nor dropped")
	_, kept := storedFor(t, f, b, "dev")
	assert.Equal(t, "red", kept.Color)
	key, gone := storedFor(t, f, a, "dev")
	assert.True(t, gone.Production, "kept for a's context")
	assert.True(t, strings.HasPrefix(key, "unbound/"), "key %q", key)
	assert.Len(t, f.confirms.messages(), before, "nothing to confirm")
	assert.Empty(t, f.audit.all()[0].Detail, "no context's tags changed")

	writeContexts(t, a, "dev")
	writeContexts(t, b, "other")
	f.core.clusters.Reload()
	_, back := storedFor(t, f, a, "dev")
	assert.True(t, back.Production, "still there when the context returns")
}

func TestSaveSettings_GuardsFollowARenamedContext(t *testing.T) {
	ctx := context.Background()
	f, a, b := devIsProduction(t)
	s := settings(t, f)
	require.NoError(t, f.core.RenameContext(ctx, a, "dev", "staging"))
	writeContexts(t, b, "dev")
	f.core.clusters.Reload()
	before := len(f.confirms.messages())

	require.NoError(t, f.core.SaveSettings(ctx, s))

	assert.True(t, f.core.tags("staging").Production)
	assert.False(t, f.core.tags("dev").Production)
	assert.Len(t, f.confirms.messages(), before, "nothing to confirm")
}

// A toggle for a cluster without a stored entry, sent with its binding.
func TestSaveSettings_NewEntryGoesToItsContext(t *testing.T) {
	ctx := context.Background()
	f, a, b := twoFiles(t, "dev", "other")
	s := settings(t, f)
	s.Clusters["dev"] = config.ClusterTags{ReadOnly: true, File: a, Context: "dev"}
	takeID(t, f, a, b)

	require.NoError(t, f.core.SaveSettings(ctx, s))

	assert.False(t, f.core.tags("dev").ReadOnly)
	_, got := storedFor(t, f, a, "dev")
	assert.True(t, got.ReadOnly)
}

func TestSaveSettings_EntryWithoutBinding(t *testing.T) {
	ctx := context.Background()

	t.Run("keeps the stored entry's binding", func(t *testing.T) {
		f, a, b := devIsProduction(t)
		takeID(t, f, a, b)
		s := settings(t, f)
		const key = "unbound/1/dev"
		require.Equal(t, a, s.Clusters[key].File)
		s.Clusters[key] = config.ClusterTags{Production: true, ReadOnly: true}

		require.NoError(t, f.core.SaveSettings(ctx, s))

		_, got := storedFor(t, f, a, "dev")
		assert.True(t, got.ReadOnly && got.Production)
		assert.False(t, f.core.tags("dev").ReadOnly)
	})

	t.Run("else takes the context holding its ID", func(t *testing.T) {
		f := newFixtureWith(t, false)
		s := settings(t, f)
		s.Clusters["dev"] = config.ClusterTags{ReadOnly: true}

		require.NoError(t, f.core.SaveSettings(ctx, s))

		_, got := storedFor(t, f, filepath.Join(f.dir, "kubeconfig"), "dev")
		assert.True(t, got.ReadOnly)
	})
}

// A snapshot whose keys make every ID look unchanged still moves the
// production flag from a's context to b's.
func TestSaveSettings_GuardsAreComparedPerContext(t *testing.T) {
	for _, deny := range []bool{false, true} {
		t.Run(fmt.Sprint("deny=", deny), func(t *testing.T) {
			ctx := context.Background()
			f, a, b := devIsProduction(t)
			require.NoError(t, f.core.SetClusterTags(ctx, "other", config.ClusterTags{Color: "red"}))
			f.audit.reset()
			f.confirms.deny = deny
			s := settings(t, f)
			s.Clusters["dev"] = config.ClusterTags{Production: true, File: b, Context: "other"}
			s.Clusters["other"] = config.ClusterTags{Color: "red", File: a, Context: "dev"}
			before := len(f.confirms.messages())

			err := f.core.SaveSettings(ctx, s)

			asked := f.confirms.messages()[before:]
			require.Len(t, asked, 1)
			assert.Contains(t, asked[0], `cluster "dev": readOnly false->false, production true->false`)
			detail := f.audit.all()[0].Detail
			assert.Contains(t, detail, `cluster "dev": readOnly false->false, production true->false`)
			assert.Contains(t, detail, `cluster "other": readOnly false->false, production false->true`)
			if deny {
				assert.Equal(t, apierr.Forbidden, codeOf(t, err))
				assert.True(t, f.core.tags("dev").Production)
				assert.False(t, f.core.tags("other").Production)
			} else {
				require.NoError(t, err)
				assert.False(t, f.core.tags("dev").Production)
				assert.True(t, f.core.tags("other").Production)
			}
		})
	}
}

// Two entries for one context would let the second hide what the first does.
func TestSaveSettings_RefusesTwoEntriesForOneContext(t *testing.T) {
	for _, keys := range [][2]string{{"aaa", "bbb"}, {"zzz", "bbb"}} {
		f, a, _ := devIsProduction(t)
		f.confirms.deny = true
		s := settings(t, f)
		delete(s.Clusters, "dev")
		s.Clusters[keys[0]] = config.ClusterTags{File: a, Context: "dev"}
		s.Clusters[keys[1]] = config.ClusterTags{Production: true, File: a, Context: "dev"}

		err := f.core.SaveSettings(context.Background(), s)

		assert.Equal(t, apierr.Invalid, codeOf(t, err), "keys %v", keys)
		assert.True(t, f.core.tags("dev").Production)
		_, got := storedFor(t, f, a, "dev")
		assert.True(t, got.Production)
	}
}

// Leftovers of a context, stored beside the entry in effect, neither block a
// save nor stand in for that entry, whatever their keys sort like.
func TestSaveSettings_LeftoverEntriesOfAContext(t *testing.T) {
	for _, leftover := range []string{"aaa", "unbound/1/dev", "zzz"} {
		t.Run(leftover, func(t *testing.T) {
			ctx := context.Background()
			f, a, _ := devIsProduction(t)
			next := f.core.clusters.BoundTags()
			cfg := f.core.clusters.Config()
			cfg.Clusters = next
			cfg.Clusters[leftover] = config.ClusterTags{Color: "red", File: a, Context: "dev"}
			require.NoError(t, cfg.Save(f.dir))
			f = reopen(t, f, cfg)

			s := settings(t, f)
			assert.NotContains(t, s.Clusters, leftover)
			before := len(f.confirms.messages())
			require.NoError(t, f.core.SaveSettings(ctx, s))
			assert.Len(t, f.confirms.messages(), before)
			assert.True(t, f.core.tags("dev").Production)

			f.confirms.deny = true
			s = settings(t, f)
			s.Clusters["dev"] = config.ClusterTags{File: a, Context: "dev"}
			assert.Equal(t, apierr.Forbidden, codeOf(t, f.core.SaveSettings(ctx, s)))
			assert.True(t, f.core.tags("dev").Production)
		})
	}
}

// reopen is f on a new manager loaded with cfg's entries, as after a restart.
func reopen(t *testing.T, f *fixture, cfg *config.Config) *fixture {
	t.Helper()
	mgr := cluster.NewManager(cfg, f.core.clusters.Sources(), f.events.emit, cluster.ManagerOptions{})
	t.Cleanup(mgr.Close)
	f.core.clusters = mgr
	return f
}

// A context that is not loaded is compared by itself, not by its key.
func TestSaveSettings_UnloadedContextUnderAnotherKey(t *testing.T) {
	ctx := context.Background()
	f, a, b := devIsProduction(t)
	takeID(t, f, a, b)
	s := settings(t, f)
	entry := s.Clusters["unbound/1/dev"]
	require.Equal(t, a, entry.File)
	delete(s.Clusters, "unbound/1/dev")
	s.Clusters["zzz"] = entry
	f.audit.reset()
	before := len(f.confirms.messages())

	require.NoError(t, f.core.SaveSettings(ctx, s))

	assert.Len(t, f.confirms.messages(), before)
	assert.Empty(t, f.audit.all()[0].Detail)

	s = settings(t, f)
	entry.Production = false
	delete(s.Clusters, "zzz")
	s.Clusters["yyy"] = entry
	f.audit.reset()

	require.NoError(t, f.core.SaveSettings(ctx, s))

	assert.Equal(t, `cluster "yyy": readOnly false->false, production true->false, aiPolicy "off"->"any"`, f.audit.all()[0].Detail)
}

// The snapshot held a hand-written entry without a binding. Spar bound it to
// the context that had its ID, which is gone again, and another has the ID.
func TestSaveSettings_UnchangedUnboundEntryStaysOffALaterContext(t *testing.T) {
	for name, withOwn := range map[string]bool{"no entry of its own": false, "with its own entry": true} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f, a, b := twoFiles(t, "other", "another")
			cfg := f.core.clusters.Config()
			cfg.SetTags("dev", config.ClusterTags{Production: true})
			require.NoError(t, cfg.Save(f.dir))
			f = reopen(t, f, cfg)
			s := settings(t, f)
			require.Equal(t, config.ClusterTags{Production: true}, s.Clusters["dev"])

			writeContexts(t, b, "dev")
			f.core.clusters.Reload()
			require.True(t, f.core.tags("dev").Production)
			writeContexts(t, b, "another")
			f.core.clusters.Reload()
			writeContexts(t, a, "dev")
			f.core.clusters.Reload()
			if withOwn {
				require.NoError(t, f.core.SetClusterTags(ctx, "dev", config.ClusterTags{Color: "red"}))
			}

			require.NoError(t, f.core.SaveSettings(ctx, s))

			assert.False(t, f.core.tags("dev").Production)
			_, kept := storedFor(t, f, b, "dev")
			assert.True(t, kept.Production)
		})
	}
}

// The ID moves to another context while the native dialog is open.
func TestSetClusterTags_ClusterChangedDuringThePrompt(t *testing.T) {
	ctx := context.Background()
	f, a, b := devIsProduction(t)
	f.confirms.during = func() {
		takeID(t, f, a, b)
		_, _, err := f.core.clusters.SetTags("dev", config.ClusterTags{Production: true}, nil)
		require.NoError(t, err)
	}

	err := f.core.SetClusterTags(ctx, "dev", config.ClusterTags{})

	assert.Equal(t, apierr.Conflict, codeOf(t, err))
	assert.Equal(t, "The cluster changed: try again", msgOf(t, err))
	assert.True(t, f.core.tags("dev").Production, "the other context keeps its guard")
}

// The dialog matches entries to clusters by file and context name.
func TestClusterFilesAreTheBindingForm(t *testing.T) {
	ctx := context.Background()
	f := newFixtureWith(t, false)
	wd, err := os.Getwd()
	require.NoError(t, err)
	rel, err := filepath.Rel(wd, filepath.Join(f.dir, "kubeconfig"))
	require.NoError(t, err)
	for _, source := range []string{f.dir + "//kubeconfig", rel} {
		f.core.clusters.SetSources([]string{source})
		bound := settings(t, f).Clusters["prod"]
		infos, err := f.core.ListClusters(ctx)
		require.NoError(t, err)
		require.NotEmpty(t, infos)
		for _, i := range infos {
			assert.Equal(t, bound.File, i.File, "source %q", source)
		}
		files, err := f.core.ListKubeconfigFiles(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{bound.File}, files, "source %q", source)
		_, err = f.core.ReadKubeconfig(ctx, files[0])
		assert.NoError(t, err, "source %q", source)
	}
}

// The entry in effect is the one under the context's ID, though a leftover's
// key sorts before it.
func TestSaveSettings_EntryUnderTheIDIsInEffect(t *testing.T) {
	f, a, _ := devIsProduction(t)
	cfg := f.core.clusters.Config()
	cfg.Clusters = f.core.clusters.BoundTags()
	// Loading moves the first of the two to the ID "dev" and keeps "ccc".
	cfg.Clusters["bbb"] = cfg.Clusters["dev"]
	delete(cfg.Clusters, "dev")
	cfg.Clusters["ccc"] = config.ClusterTags{Color: "red", File: a, Context: "dev"}
	require.NoError(t, cfg.Save(f.dir))
	f = reopen(t, f, cfg)

	got := settings(t, f).Clusters
	assert.True(t, got["dev"].Production)
	assert.NotContains(t, got, "ccc")
}
