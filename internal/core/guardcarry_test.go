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
	"github.com/SeptBlast/spar/internal/event"
)

// guardKubeconfig is newFixture's kubeconfig with the given clusters
// (name -> server) and contexts (name -> "cluster/user").
func guardKubeconfig(clusters, contexts [][2]string) string {
	var b strings.Builder
	b.WriteString("apiVersion: v1\nkind: Config\nclusters:\n")
	for _, c := range clusters {
		fmt.Fprintf(&b, "- name: %s\n  cluster: {server: %q}\n", c[0], c[1])
	}
	b.WriteString("users:\n- name: u\n  user: {token: abc}\n- name: v\n  user: {token: def}\ncontexts:\n")
	for _, c := range contexts {
		cl, user, _ := strings.Cut(c[1], "/")
		fmt.Fprintf(&b, "- name: %s\n  context: {cluster: %s, user: %s}\n", c[0], cl, user)
	}
	return b.String()
}

func tagsByName(f *fixture) map[string]config.ClusterTags {
	out := map[string]config.ClusterTags{}
	for _, i := range f.core.clusters.List() {
		out[i.Name] = i.Tags
	}
	return out
}

func TestWriteKubeconfigKeepsGuards(t *testing.T) {
	servers := [][2]string{{"dev", "https://dev"}, {"prod", "https://prod"}, {"ro", "https://ro"}}
	base := [][2]string{{"dev", "dev/u"}, {"prod", "prod/u"}, {"ro", "ro/u"}}
	var (
		production = config.ClusterTags{Production: true}
		readOnly   = config.ClusterTags{ReadOnly: true}
		none       = config.ClusterTags{}
	)
	for _, tt := range []struct {
		name     string
		clusters [][2]string
		contexts [][2]string
		asks     []string // empty: no dialog
		want     map[string]config.ClusterTags
		aiPolicy string // set on dev first
	}{
		{
			name:     "rename keeps AI off",
			aiPolicy: config.AIPolicyOff,
			contexts: [][2]string{{"dev-eu", "dev/u"}, {"prod", "prod/u"}, {"ro", "ro/u"}},
			asks:     []string{`context "dev-eu" (AI off)`},
			want:     map[string]config.ClusterTags{"dev-eu": {AIPolicy: config.AIPolicyOff}},
		},
		{
			name:     "new alias keeps AI local-only",
			aiPolicy: config.AIPolicyLocalOnly,
			contexts: append([][2]string{{"alias", "dev/v"}}, base...),
			asks:     []string{`context "alias" (AI local-only)`},
			want:     map[string]config.ClusterTags{"alias": {AIPolicy: config.AIPolicyLocalOnly}},
		},
		{
			name:     "rename keeps the guard",
			contexts: [][2]string{{"dev", "dev/u"}, {"prod-eu", "prod/u"}, {"ro", "ro/u"}},
			asks:     []string{`context "prod" (production)`, `context "prod-eu" (production)`},
			want:     map[string]config.ClusterTags{"prod-eu": production, "ro": readOnly, "dev": none},
		},
		{
			name:     "rename with a changed server keeps the guard",
			clusters: [][2]string{{"dev", "https://dev"}, {"prod", "https://prod-new"}, {"ro", "https://ro"}},
			contexts: [][2]string{{"dev", "dev/u"}, {"prod-eu", "prod/u"}, {"ro", "ro/u"}},
			asks:     []string{`context "prod-eu" (production)`},
			want:     map[string]config.ClusterTags{"prod-eu": production},
		},
		{
			name:     "new alias to a guarded server",
			contexts: append([][2]string{{"alias", "prod/v"}}, base...),
			asks:     []string{`context "alias" (production)`},
			want:     map[string]config.ClusterTags{"alias": production, "prod": production, "dev": none},
		},
		{
			name:     "new spelling of a guarded server",
			clusters: append([][2]string{{"other", "HTTPS://RO:443/"}}, servers...),
			contexts: append([][2]string{{"alias", "other/v"}}, base...),
			asks:     []string{`context "alias" (read-only)`},
			want:     map[string]config.ClusterTags{"alias": readOnly, "ro": readOnly},
		},
		{
			name:     "existing context repointed at a guarded server",
			contexts: [][2]string{{"dev", "prod/u"}, {"prod", "prod/u"}, {"ro", "ro/u"}},
			asks:     []string{`context "dev" (production)`},
			want:     map[string]config.ClusterTags{"dev": production},
		},
		{
			name:     "removal",
			contexts: [][2]string{{"dev", "dev/u"}, {"prod", "prod/u"}},
			asks:     []string{`context "ro" (read-only)`, "No context takes over"},
			want:     map[string]config.ClusterTags{"dev": none, "prod": production},
		},
		{
			name:     "unguarded edits",
			contexts: append([][2]string{{"dev2", "dev/v"}}, base...),
			want:     map[string]config.ClusterTags{"dev2": none, "prod": production, "ro": readOnly},
		},
	} {
		for _, deny := range []bool{false, true} {
			t.Run(tt.name+map[bool]string{true: " denied"}[deny], func(t *testing.T) {
				f := newFixtureWith(t, false)
				kc := filepath.Join(f.dir, "kubeconfig")
				old, err := os.ReadFile(kc)
				require.NoError(t, err)
				clusters := tt.clusters
				if clusters == nil {
					clusters = servers
				}
				next := guardKubeconfig(clusters, tt.contexts)
				dev := config.ClusterTags{AIPolicy: tt.aiPolicy}
				if tt.aiPolicy != "" {
					_, _, err := f.core.clusters.SetTags("dev", dev, nil)
					require.NoError(t, err)
				}
				f.confirms.deny = deny

				err = f.core.WriteKubeconfig(context.Background(), kc, next)

				got, rerr := os.ReadFile(kc)
				require.NoError(t, rerr)
				if len(tt.asks) == 0 {
					require.NoError(t, err)
					assert.Empty(t, f.confirms.messages())
				} else {
					require.Len(t, f.confirms.messages(), 1)
					for _, want := range tt.asks {
						assert.Contains(t, f.confirms.messages()[0], want)
					}
					if deny {
						assert.Equal(t, apierr.Forbidden, codeOf(t, err))
						assert.Equal(t, string(old), string(got))
						assert.Equal(t, map[string]config.ClusterTags{"dev": dev, "prod": production, "ro": readOnly}, tagsByName(f))
						return
					}
					require.NoError(t, err)
					assert.Equal(t, next, string(got))
				}
				have := tagsByName(f)
				for name, want := range tt.want {
					assert.Equal(t, want, have[name], name)
				}
			})
		}
	}
}

func TestWriteKubeconfigCopiedGuardsArePersistedAndAudited(t *testing.T) {
	f := newFixtureWith(t, false)
	kc := filepath.Join(f.dir, "kubeconfig")
	next := guardKubeconfig(
		[][2]string{{"prod", "https://prod"}},
		[][2]string{{"prod-eu", "prod/u"}})

	require.NoError(t, f.core.WriteKubeconfig(context.Background(), kc, next))

	saved, err := config.Load(f.dir)
	require.NoError(t, err)
	var bound []config.ClusterTags
	for _, tags := range saved.Clusters {
		if tags.Context == "prod-eu" {
			bound = append(bound, tags)
		}
	}
	assert.Equal(t, []config.ClusterTags{{Production: true, File: kc, Context: "prod-eu"}}, bound)
	// The reload that first lists the context already guards it.
	first, ok := f.events.find(func(e event.Event) bool {
		info, ok := e.Cluster.(*cluster.Info)
		return ok && info.Name == "prod-eu"
	})
	require.True(t, ok)
	assert.True(t, first.Cluster.(*cluster.Info).Tags.Production)
	var copied []string
	for _, e := range f.audit.all() {
		if e.Verb == "set-tags" {
			copied = append(copied, e.Cluster+" "+e.Detail)
		}
	}
	require.Len(t, copied, 1)
	assert.Contains(t, copied[0], "prod-eu copied by kubeconfig edit: ")
}
