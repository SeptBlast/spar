package cluster

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
)

func codeOf(t *testing.T, err error) apierr.Code {
	t.Helper()
	require.Error(t, err)
	return apierr.As(err).Code
}

func TestWriteKubeconfigRejectsOutsideSources(t *testing.T) {
	p := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	m := NewManager(&config.Config{}, []string{p}, nil, ManagerOptions{})
	t.Cleanup(m.Close)

	outside := filepath.Join(t.TempDir(), "other.yaml")
	require.NoError(t, os.WriteFile(outside, []byte("apiVersion: v1\nkind: Config\n"), 0o600))
	good, err := os.ReadFile(p)
	require.NoError(t, err)

	for _, path := range []string{outside, filepath.Join(filepath.Dir(p), "x", "..", "other.yaml"), "relative.yaml", ""} {
		assert.Equal(t, apierr.Forbidden, codeOf(t, m.WriteKubeconfig(path, string(good))), path)
		_, err := m.ReadKubeconfig(path)
		assert.Equal(t, apierr.Forbidden, codeOf(t, err), path)
	}
	// The same file reached through ".." is the configured file: allowed.
	alias := filepath.Join(filepath.Dir(p), "sub", "..", filepath.Base(p))
	require.NoError(t, m.WriteKubeconfig(alias, string(good)))
}

func TestWriteKubeconfigRejectsInvalid(t *testing.T) {
	p := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	m := NewManager(&config.Config{}, []string{p}, nil, ManagerOptions{})
	t.Cleanup(m.Close)
	before, err := os.ReadFile(p)
	require.NoError(t, err)

	err = m.WriteKubeconfig(p, "clusters: [not: valid: yaml")
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	after, err := os.ReadFile(p)
	require.NoError(t, err)
	assert.Equal(t, before, after, "an invalid write must not touch the file")
	_, err = os.Stat(p + ".bak")
	assert.True(t, os.IsNotExist(err), "no backup for a refused write")
}

func TestWriteKubeconfigKeepsBak0600(t *testing.T) {
	p := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	require.NoError(t, os.Chmod(p, 0o644))
	m := NewManager(&config.Config{}, []string{p}, nil, ManagerOptions{})
	t.Cleanup(m.Close)
	before, err := os.ReadFile(p)
	require.NoError(t, err)

	cfg, err := clientcmd.Load(before)
	require.NoError(t, err)
	cfg.Contexts["a"].Namespace = "edited"
	next, err := clientcmd.Write(*cfg)
	require.NoError(t, err)
	require.NoError(t, m.WriteKubeconfig(p, string(next)))

	bak, err := os.ReadFile(p + ".bak")
	require.NoError(t, err)
	assert.Equal(t, before, bak)
	for _, f := range []string{p, p + ".bak"} {
		st, err := os.Stat(f)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), st.Mode().Perm(), f)
	}
	got, err := m.ReadKubeconfig(p)
	require.NoError(t, err)
	assert.Contains(t, got, "edited")
	// The manager reloads: the context now carries the new namespace.
	require.Len(t, m.List(), 1)
	assert.Equal(t, "edited", m.contextOf(m.List()[0].ID).Namespace)
}

func TestBakFilesInFolderSourcesAreNotContexts(t *testing.T) {
	p := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	dir := filepath.Dir(p)
	m := NewManager(&config.Config{}, []string{dir}, nil, ManagerOptions{})
	t.Cleanup(m.Close)
	b, err := os.ReadFile(p)
	require.NoError(t, err)
	require.NoError(t, m.WriteKubeconfig(p, string(b)))
	m.Reload()
	assert.Len(t, m.List(), 1, "a.yaml.bak must not add a duplicate context")
	assert.Equal(t, []string{p}, m.KubeconfigFiles())
}

func TestRenameDeleteContext(t *testing.T) {
	p := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	appendContext(t, p, "b")
	m := NewManager(&config.Config{}, []string{p}, nil, ManagerOptions{})
	t.Cleanup(m.Close)

	assert.Equal(t, apierr.NotFound, codeOf(t, m.RenameContext(p, "nope", "z")))
	assert.Equal(t, apierr.Invalid, codeOf(t, m.RenameContext(p, "a", "b")), "target name taken")
	assert.Equal(t, apierr.Invalid, codeOf(t, m.RenameContext(p, "a", " ")))

	require.NoError(t, m.RenameContext(p, "a", "alpha"))
	load := func() *clientcmdapi.Config {
		b, err := os.ReadFile(p)
		require.NoError(t, err)
		c, err := clientcmd.Load(b)
		require.NoError(t, err)
		return c
	}
	c := load()
	assert.Contains(t, c.Contexts, "alpha")
	assert.NotContains(t, c.Contexts, "a")
	assert.Equal(t, "alpha", c.CurrentContext, "current-context follows the rename")

	require.NoError(t, m.SetContextNamespace(p, "alpha", "prod"))
	assert.Equal(t, "prod", load().Contexts["alpha"].Namespace)

	require.NoError(t, m.DeleteContext(p, "alpha"))
	c = load()
	assert.NotContains(t, c.Contexts, "alpha")
	assert.Equal(t, "", c.CurrentContext)
	assert.Equal(t, apierr.NotFound, codeOf(t, m.DeleteContext(p, "alpha")))
	assert.Equal(t, []string{"b"}, names(m))
}

func TestSetSourcesReloadsAndRewatches(t *testing.T) {
	a := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	b := writeKubeconfig(t, "b", "https://127.0.0.1:1", tokenUser)
	m := NewManager(&config.Config{}, []string{a}, nil, ManagerOptions{})
	t.Cleanup(m.Close)
	startWatch(t, m)

	m.SetSources([]string{b})
	assert.Equal(t, []string{"b"}, names(m))
	assert.Equal(t, []string{b}, m.Sources())

	// The watcher now follows b's directory.
	time.Sleep(150 * time.Millisecond)
	appendContext(t, b, "c")
	require.Eventually(t, func() bool { return len(m.List()) == 2 }, 2*time.Second, 25*time.Millisecond)
}

// Concurrent edits to one file must not drop each other's changes.
func TestConcurrentKubeconfigEditsKeepEveryChange(t *testing.T) {
	p := writeKubeconfig(t, "c0", "https://127.0.0.1:1", tokenUser)
	const n = 8
	for i := 1; i < n; i++ {
		appendContext(t, p, fmt.Sprintf("c%d", i))
	}
	m := NewManager(&config.Config{}, []string{p}, nil, ManagerOptions{})
	t.Cleanup(m.Close)

	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			assert.NoError(t, m.SetContextNamespace(p, fmt.Sprintf("c%d", i), fmt.Sprintf("ns%d", i)))
		}(i)
	}
	wg.Wait()

	b, err := os.ReadFile(p)
	require.NoError(t, err)
	c, err := clientcmd.Load(b)
	require.NoError(t, err)
	for i := 0; i < n; i++ {
		assert.Equal(t, fmt.Sprintf("ns%d", i), c.Contexts[fmt.Sprintf("c%d", i)].Namespace)
	}
}
