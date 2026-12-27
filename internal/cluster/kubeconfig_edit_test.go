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
	testingclock "k8s.io/utils/clock/testing"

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
	assert.Empty(t, backups(t, p), "no backup for a refused write")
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

	baks := backups(t, p)
	require.Len(t, baks, 1)
	bak, err := os.ReadFile(baks[0])
	require.NoError(t, err)
	assert.Equal(t, before, bak)
	for _, f := range []string{p, baks[0]} {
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
	require.NoError(t, os.WriteFile(p+".bak", b, 0o600)) // from an older Spar
	m.Reload()
	assert.Len(t, m.List(), 1, "backups must not add duplicate contexts")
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

// backups lists p's timestamped backups, oldest first.
func backups(t *testing.T, p string) []string {
	t.Helper()
	got, err := filepath.Glob(p + ".bak.*")
	require.NoError(t, err)
	return got
}

func TestBackupsKeepNewestFive(t *testing.T) {
	p := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	m := NewManager(&config.Config{}, []string{p}, nil, ManagerOptions{Clock: testingclock.NewFakeClock(now)})
	t.Cleanup(m.Close)

	// Same clock second every time: no backup may overwrite another.
	for i := range 7 {
		require.NoError(t, m.SetContextNamespace(p, "a", fmt.Sprintf("ns%d", i)))
	}
	got := backups(t, p)
	require.Len(t, got, 5)
	assert.Equal(t, p+".bak.20260102T030407", got[0])
	assert.Equal(t, p+".bak.20260102T030411", got[4])
	for i, f := range got {
		b, err := os.ReadFile(f)
		require.NoError(t, err)
		assert.Contains(t, string(b), fmt.Sprintf("namespace: ns%d\n", i+1), f)
	}
}

func TestNonKubeconfigFileInSourceFolderIsRefused(t *testing.T) {
	p := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	dir := filepath.Dir(p)
	good, err := os.ReadFile(p)
	require.NoError(t, err)
	m := NewManager(&config.Config{}, []string{dir}, nil, ManagerOptions{})
	t.Cleanup(m.Close)

	for name, body := range map[string]string{
		"text":        "-----BEGIN PRIVATE KEY-----\nsecret\n",
		"yaml":        "password: hunter2\n",
		"no-contexts": "apiVersion: v1\nkind: Config\n",
		"empty":       "",
	} {
		t.Run(name, func(t *testing.T) {
			f := filepath.Join(dir, name)
			require.NoError(t, os.WriteFile(f, []byte(body), 0o600))

			got, err := m.ReadKubeconfig(f)
			assert.Equal(t, apierr.Forbidden, codeOf(t, err))
			assert.ErrorContains(t, err, "not a kubeconfig file")
			assert.Empty(t, got)
			assert.Equal(t, apierr.Forbidden, codeOf(t, m.WriteKubeconfig(f, string(good))))
			after, err := os.ReadFile(f)
			require.NoError(t, err)
			assert.Equal(t, body, string(after))
		})
	}
}

// A folder entry swapped for a link after it was listed must not lead a write
// outside the folder.
func TestResolveTargetRefusesLinkOutOfSourceFolder(t *testing.T) {
	p := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	outside := writeKubeconfig(t, "b", "https://127.0.0.1:1", tokenUser)
	m := NewManager(&config.Config{}, []string{filepath.Dir(p)}, nil, ManagerOptions{})
	t.Cleanup(m.Close)
	_, err := m.resolveTarget(p)
	require.NoError(t, err)

	require.NoError(t, os.Remove(p))
	require.NoError(t, os.Symlink(outside, p))
	_, err = m.resolveTarget(p)
	assert.Equal(t, apierr.Forbidden, codeOf(t, err))

	require.NoError(t, os.Remove(p))
	require.NoError(t, os.Symlink(t.TempDir(), p))
	_, err = m.resolveTarget(p)
	assert.Equal(t, apierr.Forbidden, codeOf(t, err), "not a regular file")
}

func TestWriteThroughFileSourceSymlinkKeepsLink(t *testing.T) {
	target := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	link := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.Symlink(target, link))
	m := NewManager(&config.Config{}, []string{link}, nil, ManagerOptions{})
	t.Cleanup(m.Close)

	require.NoError(t, m.SetContextNamespace(link, "a", "edited"))
	st, err := os.Lstat(link)
	require.NoError(t, err)
	assert.NotZero(t, st.Mode()&os.ModeSymlink)
	got, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Contains(t, string(got), "namespace: edited")
}

// A kubeconfig that loaded and then broke can still be read and repaired.
func TestBrokenKubeconfigCanBeRepaired(t *testing.T) {
	for name, broken := range map[string]string{
		"malformed":   "clusters: [not: valid: yaml",
		"no contexts": "apiVersion: v1\nkind: Config\n",
	} {
		t.Run(name, func(t *testing.T) {
			p := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
			good, err := os.ReadFile(p)
			require.NoError(t, err)
			m := NewManager(&config.Config{}, []string{filepath.Dir(p)}, nil, ManagerOptions{})
			t.Cleanup(m.Close)
			require.NoError(t, os.WriteFile(p, []byte(broken), 0o600))
			m.Reload()

			got, err := m.ReadKubeconfig(p)
			require.NoError(t, err)
			assert.Equal(t, broken, got)
			assert.Equal(t, apierr.Invalid, codeOf(t, m.WriteKubeconfig(p, broken)), "new content is still validated")
			require.NoError(t, m.WriteKubeconfig(p, string(good)))
			assert.Equal(t, []string{"a"}, names(m))
			assert.False(t, m.List()[0].Invalid)
		})
	}
}

func TestEditOfBrokenKubeconfigIsInvalid(t *testing.T) {
	p := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	m := NewManager(&config.Config{}, []string{p}, nil, ManagerOptions{})
	t.Cleanup(m.Close)
	require.NoError(t, os.WriteFile(p, []byte("clusters: [not: valid: yaml"), 0o600))
	assert.Equal(t, apierr.Invalid, codeOf(t, m.SetContextNamespace(p, "a", "x")))
}

func TestNeverValidFileStaysRefused(t *testing.T) {
	p := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	other := filepath.Join(filepath.Dir(p), "notes")
	require.NoError(t, os.WriteFile(other, []byte("clusters: [not: valid: yaml"), 0o600))
	good, err := os.ReadFile(p)
	require.NoError(t, err)
	m := NewManager(&config.Config{}, []string{filepath.Dir(p)}, nil, ManagerOptions{})
	t.Cleanup(m.Close)

	_, err = m.ReadKubeconfig(other)
	assert.Equal(t, apierr.Forbidden, codeOf(t, err))
	assert.Equal(t, apierr.Forbidden, codeOf(t, m.WriteKubeconfig(other, string(good))))
}
