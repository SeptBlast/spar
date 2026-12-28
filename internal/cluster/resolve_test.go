package cluster

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/config"
)

func writeFile(t *testing.T, path, body string) string {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte("apiVersion: v1\nkind: Config\n"+body), 0o600))
	return path
}

func TestRESTConfigResolvesRelativePaths(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"ca.crt", "token"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600))
	}
	p := writeFile(t, filepath.Join(dir, "cfg"), `
clusters: [{name: c, cluster: {server: "https://127.0.0.1:1", certificate-authority: ca.crt}}]
users: [{name: u, user: {tokenFile: token}}]
contexts: [{name: a, context: {cluster: c, user: u}}]
`)
	cs, errs := LoadContexts([]string{p})
	require.Empty(t, errs)
	rc, err := RESTConfigFor(cs[0])
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "ca.crt"), rc.CAFile)
	assert.Equal(t, filepath.Join(dir, "token"), rc.BearerTokenFile)
	assert.EqualValues(t, clientQPS, rc.QPS)
	assert.Equal(t, clientBurst, rc.Burst)
}

func TestKubeconfigListMergesLikeKubectl(t *testing.T) {
	d1, d2 := t.TempDir(), t.TempDir()
	// a.yaml defines context "x" and the shared user; b.yaml defines the
	// cluster "x" uses, a shadowing "x" and a context using a's user.
	a := writeFile(t, filepath.Join(d1, "a.yaml"), `
users: [{name: shared, user: {token: from-a}}]
contexts: [{name: x, context: {cluster: remote, user: shared}}]
`)
	b := writeFile(t, filepath.Join(d2, "b.yaml"), `
clusters:
- {name: remote, cluster: {server: "https://b.example:1", certificate-authority: ca.crt}}
- {name: own, cluster: {server: "https://own.example:1"}}
users: [{name: shared, user: {token: from-b}}]
contexts:
- {name: x, context: {cluster: own, user: shared}}
- {name: z, context: {cluster: remote, user: shared}}
`)
	require.NoError(t, os.WriteFile(filepath.Join(d2, "ca.crt"), []byte("x"), 0o600))
	t.Setenv("KUBECONFIG", a+string(os.PathListSeparator)+b)

	cs, errs := LoadContexts(DefaultSources())
	require.Empty(t, errs)
	require.Equal(t, []string{"x", "x@b.yaml", "z"}, ids(cs))
	want := []struct{ server, token string }{
		{"https://b.example:1", "from-a"},   // the context kubectl sees
		{"https://own.example:1", "from-b"}, // hidden by kubectl: its own file
		{"https://b.example:1", "from-a"},   // first user definition wins
	}
	for i, w := range want {
		assert.Equal(t, w.server, cs[i].Server, cs[i].ID)
		rc, err := RESTConfigFor(cs[i])
		require.NoError(t, err, cs[i].ID)
		assert.Equal(t, w.server, rc.Host, cs[i].ID)
		assert.Equal(t, w.token, rc.BearerToken, cs[i].ID)
	}
	rc, err := RESTConfigFor(cs[0])
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(d2, "ca.crt"), rc.CAFile, "resolved against the defining file")

	// Files outside $KUBECONFIG are never merged.
	t.Setenv("KUBECONFIG", "")
	cs, _ = LoadContexts([]string{a, b})
	assert.Empty(t, cs[0].Server)
}

func TestReloadReplacesConnectionWhenCredentialChanges(t *testing.T) {
	p := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	m := NewManager(&config.Config{}, []string{p}, nil,
		ManagerOptions{Connector: func(Context) (*Conn, error) { return &Conn{}, nil }})
	t.Cleanup(m.Close)
	dropped := 0
	m.OnDisconnect(func(string, *Conn) { dropped++ })
	_, err := m.Connect(context.Background(), "a")
	require.NoError(t, err)
	m.Reload()
	assert.Zero(t, dropped)

	b, err := os.ReadFile(p)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(p, []byte(strings.Replace(string(b), "token: abc", "token: other", 1)), 0o600))
	m.Reload()
	assert.Equal(t, 1, dropped)
	assert.Equal(t, Disconnected, m.List()[0].State)
	assert.NotContains(t, m.contextOf("a").Credential, "other")
}
