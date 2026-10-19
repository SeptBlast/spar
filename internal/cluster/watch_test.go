package cluster

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/config"
)

func startWatch(t *testing.T, m *Manager) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Watch(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			assert.ErrorIs(t, err, context.Canceled)
		case <-time.After(2 * time.Second):
			t.Error("Watch did not return after cancel")
		}
	})
	// Let the watcher register its directories before the test mutates files.
	time.Sleep(150 * time.Millisecond)
}

func names(m *Manager) []string {
	var out []string
	for _, i := range m.List() {
		out = append(out, i.Name)
	}
	return out
}

func appendContext(t *testing.T, path, name string) {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	s := string(b)
	s = strings.Replace(s, "contexts:\n", "contexts:\n- name: "+name+"\n  context: {cluster: c-"+name+", user: u-"+name+"}\n", 1)
	s = strings.Replace(s, "clusters:\n", "clusters:\n- name: c-"+name+"\n  cluster: {server: https://127.0.0.1:2}\n", 1)
	s = strings.Replace(s, "users:\n", "users:\n- name: u-"+name+"\n  user: {token: x}\n", 1)
	require.NoError(t, os.WriteFile(path, []byte(s), 0o600))
}

func TestWatcherPicksUpNewContext(t *testing.T) {
	p := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	m := NewManager(&config.Config{}, []string{p}, nil, ManagerOptions{})
	t.Cleanup(m.Close)
	startWatch(t, m)

	appendContext(t, p, "b")
	require.Eventually(t, func() bool { return len(m.List()) == 2 }, 2*time.Second, 25*time.Millisecond)
	assert.ElementsMatch(t, []string{"a", "b"}, names(m))
}

func TestWatcherMalformedFileKeepsOtherSources(t *testing.T) {
	pa := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	pb := writeKubeconfig(t, "b", "https://127.0.0.1:1", tokenUser)
	m := NewManager(&config.Config{}, []string{pa, pb}, nil, ManagerOptions{})
	t.Cleanup(m.Close)
	startWatch(t, m)

	require.NoError(t, os.WriteFile(pb, []byte("{{ not: [yaml"), 0o600))
	require.Eventually(t, func() bool {
		for _, i := range m.List() {
			if i.Name == "b" && i.Invalid {
				return true
			}
		}
		return false
	}, 2*time.Second, 25*time.Millisecond)
	for _, i := range m.List() {
		assert.Equal(t, i.Name == "b", i.Invalid, i.Name)
	}
	assert.ElementsMatch(t, []string{"a", "b"}, names(m))
}

func TestWatcherDebounces(t *testing.T) {
	p := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	m := NewManager(&config.Config{}, []string{p}, nil, ManagerOptions{})
	t.Cleanup(m.Close)
	startWatch(t, m)

	for i := 0; i < 5; i++ {
		appendContext(t, p, "x"+string(rune('a'+i)))
		time.Sleep(20 * time.Millisecond)
	}
	require.Eventually(t, func() bool { return m.reloadCount.Load() >= 1 }, 2*time.Second, 25*time.Millisecond)
	time.Sleep(700 * time.Millisecond) // well past one more debounce window
	assert.EqualValues(t, 1, m.reloadCount.Load())
	assert.Len(t, m.List(), 6)
}

func TestWatcherNewFileInDirectorySource(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(&config.Config{}, []string{dir}, nil, ManagerOptions{})
	t.Cleanup(m.Close)
	startWatch(t, m)

	src := writeKubeconfig(t, "d", "https://127.0.0.1:1", tokenUser)
	b, err := os.ReadFile(src)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(dir+"/d.yaml", b, 0o600))
	require.Eventually(t, func() bool { return len(m.List()) == 1 }, 2*time.Second, 25*time.Millisecond)
}
