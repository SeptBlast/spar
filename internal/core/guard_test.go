package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/stream"
)

func lastEntry(t *testing.T, f *fixture) audit.Entry {
	t.Helper()
	all := f.audit.all()
	require.NotEmpty(t, all)
	return all[len(all)-1]
}

func TestSetClusterTagsConfirmsOnlyWhenClearingAGuard(t *testing.T) {
	both := config.ClusterTags{ReadOnly: true, Production: true}
	for _, tt := range []struct {
		name      string
		id        string
		tags      config.ClusterTags
		noDialog  bool
		deny      bool
		asks      bool
		forbidden bool
	}{
		{name: "set", id: "dev", tags: both},
		{name: "colour only", id: "prod", tags: config.ClusterTags{Production: true, Color: "red"}},
		{name: "clear readOnly", id: "ro", asks: true},
		{name: "clear production", id: "prod", asks: true},
		{name: "swap guard", id: "prod", tags: config.ClusterTags{ReadOnly: true}, asks: true},
		{name: "denied", id: "ro", deny: true, asks: true, forbidden: true},
		{name: "no dialog fails closed", id: "prod", noDialog: true, forbidden: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixtureWith(t, false)
			f.confirms.deny = tt.deny
			if tt.noDialog {
				f.core.confirmFn = nil
			}
			before := f.core.tags(tt.id)

			err := f.core.SetClusterTags(context.Background(), tt.id, tt.tags)

			asked := f.confirms.messages()
			if tt.asks {
				require.Len(t, asked, 1)
				assert.Contains(t, asked[0], `"`+tt.id+`"`)
			} else {
				assert.Empty(t, asked)
			}
			e := lastEntry(t, f)
			assert.Equal(t, "set-tags", e.Verb)
			assert.Equal(t, tt.id, e.Cluster)
			assert.Equal(t, tagChange(before, tt.tags), e.Detail)
			if tt.forbidden {
				assert.Equal(t, apierr.Forbidden, codeOf(t, err))
				assert.Equal(t, "cancelled by user", msgOf(t, err))
				assert.Equal(t, before, f.core.tags(tt.id))
				assert.Equal(t, "error", e.Result)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.tags, f.core.tags(tt.id))
			assert.Equal(t, "ok", e.Result)
		})
	}
}

func TestSaveSettingsConfirmsClearedGuardsAndAddedSources(t *testing.T) {
	extra := filepath.Join(t.TempDir(), "extra.yaml")
	for _, tt := range []struct {
		name   string
		mutate func(*Settings)
		asks   []string // substrings of the one dialog; none means no dialog
		detail string
	}{
		{name: "unchanged", mutate: func(*Settings) {}},
		{
			name:   "setting a guard",
			mutate: func(s *Settings) { s.Clusters["dev"] = config.ClusterTags{Production: true} },
			detail: `cluster "dev": readOnly false->false, production false->true`,
		},
		{
			name:   "clearing readOnly",
			mutate: func(s *Settings) { s.Clusters["ro"] = config.ClusterTags{} },
			asks:   []string{`cluster "ro": readOnly true->false`},
			detail: `cluster "ro": readOnly true->false, production false->false`,
		},
		{
			name:   "dropping a tag entry",
			mutate: func(s *Settings) { delete(s.Clusters, "prod") },
			asks:   []string{`cluster "prod": readOnly false->false, production true->false`},
			detail: `cluster "prod": readOnly false->false, production true->false`,
		},
		{
			name:   "adding a source",
			mutate: func(s *Settings) { s.KubeconfigSources = []string{extra} },
			asks:   []string{extra},
			detail: `sources added ["` + extra + `"]`,
		},
	} {
		for _, deny := range []bool{false, true} {
			t.Run(tt.name+map[bool]string{true: " denied"}[deny], func(t *testing.T) {
				ctx := context.Background()
				f := newFixtureWith(t, false)
				f.confirms.deny = deny
				s, err := f.core.GetSettings(ctx)
				require.NoError(t, err)
				tags := map[string]config.ClusterTags{}
				for k, v := range s.Clusters {
					tags[k] = v
				}
				s.Clusters = tags
				tt.mutate(&s)

				err = f.core.SaveSettings(ctx, s)

				asked := f.confirms.messages()
				if len(tt.asks) == 0 {
					require.NoError(t, err)
					assert.Empty(t, asked)
				} else {
					require.Len(t, asked, 1)
					for _, want := range tt.asks {
						assert.Contains(t, asked[0], want)
					}
				}
				e := lastEntry(t, f)
				assert.Equal(t, "save-settings", e.Verb)
				assert.Equal(t, tt.detail, e.Detail)
				if deny && len(tt.asks) > 0 {
					assert.Equal(t, apierr.Forbidden, codeOf(t, err))
					assert.Equal(t, "error", e.Result)
					_, serr := os.Stat(filepath.Join(f.dir, "config.yaml"))
					assert.True(t, os.IsNotExist(serr), "a cancelled save writes nothing")
					assert.True(t, f.core.tags("ro").ReadOnly)
					assert.True(t, f.core.tags("prod").Production)
					return
				}
				require.NoError(t, err)
				assert.Equal(t, "ok", e.Result)
			})
		}
	}
}

func TestWriteKubeconfigConfirmsCredentialPlugins(t *testing.T) {
	const base = `apiVersion: v1
kind: Config
clusters: [{name: dev, cluster: {server: "https://dev"}}]
contexts: [{name: dev, context: {cluster: dev, user: u}}]
users: [{name: u, user: USER}]
`
	const execUser = `{exec: {apiVersion: client.authentication.k8s.io/v1, command: aws, args: [eks, get-token], interactiveMode: Never}}`
	for _, tt := range []struct {
		name     string
		from, to string
		asks     string
	}{
		{name: "add exec", from: "{token: a}", to: execUser, asks: `["aws" "eks" "get-token"]`},
		{name: "change exec args", from: execUser, to: strings.Replace(execUser, "get-token", "other", 1), asks: `"other"`},
		{name: "add exec env", from: execUser, to: strings.Replace(execUser, "command: aws,", "command: aws, env: [{name: P, value: x}],", 1), asks: `env "P=x"`},
		{name: "add auth-provider", from: "{token: a}", to: `{auth-provider: {name: gcp, config: {cmd-path: /tmp/x}}}`, asks: `auth provider "gcp" running "/tmp/x `},
		{name: "unchanged exec", from: execUser, to: execUser},
		{name: "token change", from: "{token: a}", to: "{token: b}"},
		{name: "remove exec", from: execUser, to: "{token: b}"},
	} {
		for _, deny := range []bool{false, true} {
			t.Run(tt.name+map[bool]string{true: " denied"}[deny], func(t *testing.T) {
				ctx := context.Background()
				f := newFixtureWith(t, false)
				kc := filepath.Join(f.dir, "kubeconfig")
				old := strings.Replace(base, "USER", tt.from, 1)
				next := strings.Replace(base, "USER", tt.to, 1)
				require.NoError(t, os.WriteFile(kc, []byte(old), 0o600))
				f.confirms.deny = deny

				err := f.core.WriteKubeconfig(ctx, kc, next)

				got, rerr := os.ReadFile(kc)
				require.NoError(t, rerr)
				if tt.asks == "" {
					require.NoError(t, err)
					assert.Empty(t, f.confirms.messages())
					return
				}
				require.Len(t, f.confirms.messages(), 1)
				assert.Contains(t, f.confirms.messages()[0], tt.asks)
				if deny {
					assert.Equal(t, apierr.Forbidden, codeOf(t, err))
					assert.Equal(t, old, string(got))
					assert.Equal(t, "error", lastEntry(t, f).Result)
					return
				}
				require.NoError(t, err)
				assert.Equal(t, next, string(got))
			})
		}
	}
}

func replicated(replicas int64) *unstructured.Unstructured {
	u := configMap("cm1", "default", "5")
	u.Object["spec"] = map[string]any{"replicas": replicas}
	return u
}

func TestApplyScaleToZeroOnProductionNeedsConfirm(t *testing.T) {
	const zero = cmYAML + "spec:\n  replicas: 0\n"
	for _, tt := range []struct {
		name    string
		cluster string
		live    int64
		yaml    string
		asks    bool
	}{
		{name: "production from 3 to 0", cluster: "prod", live: 3, yaml: zero, asks: true},
		{name: "production already 0", cluster: "prod", live: 0, yaml: zero},
		{name: "production from 3 to 1", cluster: "prod", live: 3, yaml: cmYAML + "spec:\n  replicas: 1\n"},
		{name: "not production", cluster: "dev", live: 3, yaml: zero},
	} {
		for _, deny := range []bool{false, true} {
			t.Run(tt.name+map[bool]string{true: " denied"}[deny], func(t *testing.T) {
				f := newFixture(t, replicated(tt.live))
				f.confirms.deny = deny
				ref := stream.ObjectRef{Cluster: tt.cluster, GVR: cmGVR, Namespace: "default", Name: "cm1"}

				_, err := f.core.Apply(context.Background(), ref, tt.yaml, "5")

				updated := false
				for _, a := range f.clusters[tt.cluster].dyn.Actions() {
					updated = updated || a.GetVerb() == "update"
				}
				if tt.asks {
					require.Len(t, f.confirms.messages(), 1)
					assert.Contains(t, f.confirms.messages()[0], "from 3 replicas to 0")
				} else {
					assert.Empty(t, f.confirms.messages())
				}
				if tt.asks && deny {
					assert.Equal(t, apierr.Forbidden, codeOf(t, err))
					assert.False(t, updated)
					assert.Equal(t, "forbidden: cancelled by user", lastEntry(t, f).Error)
					return
				}
				require.NoError(t, err)
				assert.True(t, updated)
			})
		}
	}
}

func TestApplyScaleToZeroSurvivesAnExpiredCallDeadline(t *testing.T) {
	f := newFixture(t, replicated(3))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.confirms.during = cancel // the call's deadline passes in the dialog
	ref := stream.ObjectRef{Cluster: "prod", GVR: cmGVR, Namespace: "default", Name: "cm1"}
	_, err := f.core.Apply(ctx, ref, cmYAML+"spec:\n  replicas: 0\n", "5")
	require.NoError(t, err)
}

// stubSessions makes sessions run until cancelled. Call once, before opening.
func stubSessions(f *fixture) {
	f.core.execFn = func(ctx context.Context, _ *rest.Config, _ kubernetes.Interface, _ ops.ExecRequest, _ *ops.Session, _ func([]byte)) error {
		<-ctx.Done()
		return ctx.Err()
	}
	f.core.logsFn = func(ctx context.Context, _ kubernetes.Interface, _ ops.LogsRequest, _ func([]string), _ ops.LogOptions) error {
		<-ctx.Done()
		return ctx.Err()
	}
}

// openSessions starts an exec and a log session on cluster id and returns
// their IDs.
func openSessions(t *testing.T, f *fixture, id string) (exec, logs string) {
	t.Helper()
	ctx := context.Background()
	exec, err := f.core.OpenExec(ctx, ops.ExecRequest{Cluster: id, Namespace: "default", Pod: "p1"})
	require.NoError(t, err)
	logs, err = f.core.OpenLogs(ctx, ops.LogsRequest{Cluster: id, Namespace: "default", Pod: "p1"})
	require.NoError(t, err)
	return exec, logs
}

func requireClosed(t *testing.T, f *fixture, ids ...string) {
	t.Helper()
	for _, id := range ids {
		require.Eventually(t, func() bool {
			_, ok := f.events.find(func(e event.Event) bool { return e.Type == "session-closed" && e.SessionID == id })
			return ok
		}, 2*time.Second, 5*time.Millisecond)
	}
}

func TestSessionsCloseWithTheirCluster(t *testing.T) {
	ctx := context.Background()
	for _, tt := range []struct {
		name     string
		act      func(t *testing.T, f *fixture)
		logsStay bool
	}{
		{name: "disconnect", act: func(t *testing.T, f *fixture) {
			require.NoError(t, f.core.DisconnectCluster(ctx, "dev"))
		}},
		{name: "credentials expired", act: func(_ *testing.T, f *fixture) {
			conn, _ := f.core.clusters.Get("dev")
			f.core.clusters.MarkAuthExpired("dev", conn, "expired")
		}},
		{name: "removed from kubeconfig", act: func(t *testing.T, f *fixture) {
			require.NoError(t, f.core.DeleteContext(ctx, filepath.Join(f.dir, "kubeconfig"), "dev"))
		}},
		{name: "tagged read-only", logsStay: true, act: func(t *testing.T, f *fixture) {
			require.NoError(t, f.core.SetClusterTags(ctx, "dev", config.ClusterTags{ReadOnly: true}))
		}},
		{name: "read-only in settings", logsStay: true, act: func(t *testing.T, f *fixture) {
			s, err := f.core.GetSettings(ctx)
			require.NoError(t, err)
			s.Clusters = map[string]config.ClusterTags{"dev": {ReadOnly: true}, "prod": {Production: true}, "ro": {ReadOnly: true}}
			require.NoError(t, f.core.SaveSettings(ctx, s))
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			stubSessions(f)
			exec, logs := openSessions(t, f, "dev")
			otherExec, otherLogs := openSessions(t, f, "prod")

			tt.act(t, f)

			requireClosed(t, f, exec)
			err := f.core.SessionInput(ctx, exec, "x")
			assert.Equal(t, apierr.NotFound, codeOf(t, err))
			if tt.logsStay {
				require.NoError(t, f.core.CloseSession(ctx, logs), "log session still open")
			}
			requireClosed(t, f, logs)
			require.NoError(t, f.core.CloseSession(ctx, otherExec), "other cluster untouched")
			require.NoError(t, f.core.CloseSession(ctx, otherLogs))
		})
	}
}

func TestSensitiveActionsAreAudited(t *testing.T) {
	ctx := context.Background()
	f, secret := secretFixture(t)
	f.audit.reset()

	_, err := f.core.Get(ctx, secret, GetOptions{})
	require.NoError(t, err)
	assert.Empty(t, f.audit.all(), "a masked read is not audited")
	_, err = f.core.Get(ctx, secret, GetOptions{RevealSecret: true})
	require.NoError(t, err)
	e := lastEntry(t, f)
	assert.Equal(t, []string{"reveal-secret", secret.Cluster, secret.Namespace, secret.Name, "ok"},
		[]string{e.Verb, e.Cluster, e.Namespace, e.Name, e.Result})

	require.NoError(t, f.core.DisconnectCluster(ctx, "dev"))
	assert.Equal(t, "disconnect", lastEntry(t, f).Verb)
	require.NoError(t, f.core.ConnectCluster(ctx, "dev"))
	e = lastEntry(t, f)
	assert.Equal(t, []string{"connect", "dev", "ok"}, []string{e.Verb, e.Cluster, e.Result})

	f.core.execFn = func(context.Context, *rest.Config, kubernetes.Interface, ops.ExecRequest, *ops.Session, func([]byte)) error {
		return nil
	}
	f.core.logsFn = func(context.Context, kubernetes.Interface, ops.LogsRequest, func([]string), ops.LogOptions) error {
		return nil
	}
	_, err = f.core.OpenExec(ctx, ops.ExecRequest{Cluster: "dev", Namespace: "default", Pod: "p1", Container: "app", Command: []string{"ls", "-l"}})
	require.NoError(t, err)
	e = lastEntry(t, f)
	assert.Equal(t, "app", e.Container)
	assert.Equal(t, []string{"ls", "-l"}, e.Command)
	_, err = f.core.OpenLogs(ctx, ops.LogsRequest{Cluster: "dev", Namespace: "default", Pod: "p1", Container: "side"})
	require.NoError(t, err)
	e = lastEntry(t, f)
	assert.Equal(t, []string{"open-logs", "p1", "side"}, []string{e.Verb, e.Name, e.Container})
}

func TestParserTextIsNeitherStoredNorEchoed(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, configMap("cm1", "default", "5"))
	ref := stream.ObjectRef{Cluster: "dev", GVR: cmGVR, Namespace: "default", Name: "cm1"}
	kc := filepath.Join(f.dir, "kubeconfig")

	_, applyErr := f.core.Apply(ctx, ref, "a: [hunter2\n", "5")
	writeErr := f.core.WriteKubeconfig(ctx, kc, "users: hunter2\n")

	for _, err := range []error{applyErr, writeErr} {
		assert.Equal(t, apierr.Invalid, codeOf(t, err))
		msg := msgOf(t, err)
		assert.NotContains(t, msg, "\n")
		assert.NotContains(t, msg, "hunter2")
		assert.LessOrEqual(t, len(msg), maxDetailLen+len("malformed YAML: ..."))
	}
	entries := f.audit.all()
	require.Len(t, entries, 2)
	assert.Equal(t, "invalid: malformed YAML", entries[0].Error)
	assert.Equal(t, "invalid: invalid kubeconfig", entries[1].Error)
}

func TestAuditError(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want string
	}{
		{apierr.New(apierr.Forbidden, `secrets "s" is forbidden: User "u" cannot get`), `forbidden: secrets "s" is forbidden`},
		{apierr.New(apierr.NotFound, `cluster "x" not found`), `not_found: cluster "x" not found`},
		{apierr.New(apierr.Conflict, "stale: {secret}"), "conflict: stale"},
		{apierr.New(apierr.Invalid, `ConfigMap "c" is invalid: data: "hunter2"`), "invalid: invalid request"},
		{apierr.New(apierr.Unreachable, "Get https://token@host: refused"), "unreachable: cluster unreachable or not connected"},
		{apierr.New(apierr.AuthExpired, "plugin said hunter2"), "auth_expired: credentials expired or rejected"},
		{errors.New("boom hunter2"), "internal: internal error"},
	} {
		assert.Equal(t, tt.want, auditError(tt.err))
	}
}

func TestBootstrapMalformedConfigFallsBackToDefaults(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "spar")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	const broken = "clusters: [not a map\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(broken), 0o600))
	t.Setenv("SPAR_HOME", dir)
	t.Setenv("KUBECONFIG", filepath.Join(dir, "missing-kubeconfig"))
	t.Setenv("KUBE_FEATURE_WatchListClient", "true")
	ev := &events{}

	c, shutdown, err := Bootstrap(context.Background(), ev.emit, Options{})
	require.NoError(t, err)
	t.Cleanup(shutdown)

	copies, err := filepath.Glob(filepath.Join(dir, "config.yaml.invalid-*"))
	require.NoError(t, err)
	require.Len(t, copies, 1)
	b, err := os.ReadFile(copies[0])
	require.NoError(t, err)
	assert.Equal(t, broken, string(b))
	st, err := os.Stat(copies[0])
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())

	got, ok := ev.find(func(e event.Event) bool { return e.Type == "config-error" })
	require.True(t, ok)
	assert.Contains(t, got.Error.Message, copies[0])

	ctx := context.Background()
	s, err := c.GetSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, got.Error.Message, s.ConfigError)
	assert.Empty(t, s.Clusters)
	require.NoError(t, c.SaveSettings(ctx, s))
	s, err = c.GetSettings(ctx)
	require.NoError(t, err)
	assert.Empty(t, s.ConfigError, "a save replaces the broken file")
}
