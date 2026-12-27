package cluster

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	testingclock "k8s.io/utils/clock/testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/event"
)

type recorder struct {
	mu     sync.Mutex
	events []Info
}

func (r *recorder) emit(ev event.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ev.Type == "cluster-state" {
		r.events = append(r.events, *ev.Cluster.(*Info))
	}
}

func (r *recorder) states() []State {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []State
	for _, i := range r.events {
		out = append(out, i.State)
	}
	return out
}

// writeKubeconfig writes a one-context kubeconfig named name and returns its path.
func writeKubeconfig(t *testing.T, name, server, userBlock string) string {
	t.Helper()
	body := fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: %[1]s
clusters:
- name: c-%[1]s
  cluster: {server: %[2]s, insecure-skip-tls-verify: true}
users:
- name: u-%[1]s
  user:
%[3]s
contexts:
- name: %[1]s
  context: {cluster: c-%[1]s, user: u-%[1]s, namespace: team}
`, name, server, userBlock)
	p := filepath.Join(t.TempDir(), name+".yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const tokenUser = "    token: abc"

func versionServer(t *testing.T, status int, delay time.Duration) *httptest.Server {
	t.Helper()
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-done:
			case <-r.Context().Done():
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write([]byte(`{"major":"1","minor":"30","gitVersion":"v1.30.0"}`))
		} else {
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","code":` + fmt.Sprint(status) + `}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newMgr(t *testing.T, rec *recorder, opts ManagerOptions, paths ...string) *Manager {
	t.Helper()
	m := NewManager(&config.Config{}, paths, rec.emit, opts)
	t.Cleanup(m.Close)
	return m
}

func TestConnectReady(t *testing.T) {
	srv := versionServer(t, 200, 0)
	rec := &recorder{}
	m := newMgr(t, rec, ManagerOptions{}, writeKubeconfig(t, "ok", srv.URL, tokenUser))

	if got := m.List(); len(got) != 1 || got[0].State != Disconnected || got[0].DefaultNamespace != "team" {
		t.Fatalf("initial list = %+v", got)
	}
	conn, err := m.Connect(context.Background(), "ok")
	if err != nil || conn == nil || conn.Kube == nil || conn.Dynamic == nil || conn.Metadata == nil {
		t.Fatalf("connect: %v %+v", err, conn)
	}
	if got := rec.states(); len(got) != 2 || got[0] != Connecting || got[1] != Ready {
		t.Fatalf("events = %v", got)
	}
	if c, ok := m.Get("ok"); !ok || c != conn {
		t.Fatal("Get should return the connection")
	}
	again, err := m.Connect(context.Background(), "ok")
	if err != nil || again != conn || len(rec.states()) != 2 {
		t.Fatal("Connect must be idempotent when Ready")
	}
}

func TestHealth401IsAuthExpired(t *testing.T) {
	srv := versionServer(t, 401, 0)
	rec := &recorder{}
	m := newMgr(t, rec, ManagerOptions{}, writeKubeconfig(t, "a", srv.URL, tokenUser))
	_, err := m.Connect(context.Background(), "a")
	if ae := apierr.As(err); ae.Code != apierr.AuthExpired {
		t.Fatalf("err = %v", err)
	}
	if m.List()[0].State != AuthExpired {
		t.Fatalf("state = %v", m.List()[0].State)
	}
	if len(m.retryDelays("a")) != 0 {
		t.Fatal("auth_expired must not schedule retries")
	}
}

func TestHealthExecPluginFailureIsAuthExpired(t *testing.T) {
	srv := versionServer(t, 200, 0)
	user := `    exec:
      apiVersion: client.authentication.k8s.io/v1
      command: /bin/false
      interactiveMode: Never`
	m := newMgr(t, &recorder{}, ManagerOptions{}, writeKubeconfig(t, "x", srv.URL, user))
	_, err := m.Connect(context.Background(), "x")
	if ae := apierr.As(err); ae.Code != apierr.AuthExpired {
		t.Fatalf("err = %v", err)
	}
}

func TestProbeTimeoutIsUnreachable(t *testing.T) {
	srv := versionServer(t, 200, 10*time.Second)
	m := newMgr(t, &recorder{}, ManagerOptions{ProbeTimeout: 200 * time.Millisecond, BackoffMin: time.Hour},
		writeKubeconfig(t, "slow", srv.URL, tokenUser))
	start := time.Now()
	_, err := m.Connect(context.Background(), "slow")
	if time.Since(start) > time.Second {
		t.Fatalf("took %v", time.Since(start))
	}
	if ae := apierr.As(err); ae.Code != apierr.Unreachable {
		t.Fatalf("err = %v", err)
	}
	if m.List()[0].State != Unreachable {
		t.Fatalf("state = %v", m.List()[0].State)
	}
}

func TestReconnectBackoffDoublesToMax(t *testing.T) {
	fc := testingclock.NewFakeClock(time.Unix(1000, 0))
	p := writeKubeconfig(t, "down", "https://127.0.0.1:1", tokenUser)
	var mu sync.Mutex
	calls := 0
	m := newMgr(t, &recorder{}, ManagerOptions{
		Clock: fc,
		Connector: func(Context) (*Conn, error) {
			mu.Lock()
			defer mu.Unlock()
			calls++
			if calls == 1 {
				return &Conn{}, nil
			}
			return nil, errors.New("dial tcp: connection refused")
		},
	}, p)
	dropLive(t, m, "down")
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second,
		16 * time.Second, 32 * time.Second, 60 * time.Second, 60 * time.Second}
	for i := 1; i < len(want); i++ {
		prev := want[i-1]
		waitFor(t, func() bool { return fc.HasWaiters() })
		fc.Step(prev)
		waitFor(t, func() bool { return len(m.retryDelays("down")) == i+1 })
	}
	got := m.retryDelays("down")
	for i := range want[:len(got)] {
		if got[i] != want[i] {
			t.Fatalf("delays = %v, want prefix of %v", got, want)
		}
	}
}

// dropLive connects id (the Connector must succeed first), then simulates
// the live connection dropping: Degraded, and a reconnect that fails as
// Unreachable.
func dropLive(t *testing.T, m *Manager, id string) {
	t.Helper()
	if _, err := m.Connect(context.Background(), id); err != nil {
		t.Fatalf("first connect: %v", err)
	}
	m.MarkDegraded(id, "watch failed")
	if _, err := m.Connect(context.Background(), id); apierr.As(err).Code != apierr.Unreachable {
		t.Fatalf("reconnect err = %v", err)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestBackoffResetsAfterSuccess(t *testing.T) {
	fc := testingclock.NewFakeClock(time.Unix(1000, 0))
	var mu sync.Mutex
	fail := false
	m := newMgr(t, &recorder{}, ManagerOptions{Clock: fc, Connector: func(c Context) (*Conn, error) {
		mu.Lock()
		defer mu.Unlock()
		if fail {
			return nil, errors.New("connection refused")
		}
		return &Conn{}, nil
	}}, writeKubeconfig(t, "f", "https://127.0.0.1:1", tokenUser))
	if _, err := m.Connect(context.Background(), "f"); err != nil {
		t.Fatal(err)
	}
	m.MarkDegraded("f", "x")
	mu.Lock()
	fail = true
	mu.Unlock()
	_, _ = m.Connect(context.Background(), "f")
	mu.Lock()
	fail = false
	mu.Unlock()
	waitFor(t, fc.HasWaiters)
	fc.Step(time.Second)
	waitFor(t, func() bool { return m.List()[0].State == Ready })
	if len(m.retryDelays("f")) != 0 {
		t.Fatal("delays should reset on success")
	}
}

// A first connect that fails is never retried in the background: Spar
// contacts a cluster only on an explicit user action.
func TestFirstConnectFailureIsNotRetried(t *testing.T) {
	fc := testingclock.NewFakeClock(time.Unix(1000, 0))
	var calls atomic.Int64
	m := newMgr(t, &recorder{}, ManagerOptions{Clock: fc, Connector: func(Context) (*Conn, error) {
		calls.Add(1)
		return nil, errors.New("dial tcp: connection refused")
	}}, writeKubeconfig(t, "down", "https://127.0.0.1:1", tokenUser))
	if _, err := m.Connect(context.Background(), "down"); apierr.As(err).Code != apierr.Unreachable {
		t.Fatalf("err = %v", err)
	}
	if d := m.retryDelays("down"); len(d) != 0 || fc.HasWaiters() {
		t.Fatalf("first-connect failure scheduled retries %v", d)
	}
	fc.Step(time.Hour)
	time.Sleep(20 * time.Millisecond)
	if calls.Load() != 1 {
		t.Fatalf("dialled %d times", calls.Load())
	}
}

const execUser = `    exec:
      apiVersion: client.authentication.k8s.io/v1
      command: /bin/false
      interactiveMode: Never`

// A context whose credentials come from an exec plugin (or auth-provider)
// is never retried in the background, even after it was Ready: a retry
// would re-run the plugin, which may open a browser login.
func TestExecAuthContextIsNeverRetried(t *testing.T) {
	authProvider := `    auth-provider:
      name: oidc
      config: {idp-issuer-url: "https://idp.example"}`
	for name, user := range map[string]string{"exec": execUser, "authprovider": authProvider} {
		t.Run(name, func(t *testing.T) {
			fc := testingclock.NewFakeClock(time.Unix(1000, 0))
			var calls atomic.Int64
			m := newMgr(t, &recorder{}, ManagerOptions{Clock: fc, Connector: func(Context) (*Conn, error) {
				if calls.Add(1) == 1 {
					return &Conn{}, nil
				}
				return nil, errors.New("dial tcp: connection refused")
			}}, writeKubeconfig(t, name, "https://127.0.0.1:1", user))
			if c := m.contextOf(name); !c.ExecAuth {
				t.Fatalf("ExecAuth not detected: %+v", c)
			}
			dropLive(t, m, name)
			if d := m.retryDelays(name); len(d) != 0 || fc.HasWaiters() {
				t.Fatalf("exec-auth context scheduled retries %v", d)
			}
		})
	}
}

// An exec plugin that hangs past the probe timeout is an auth problem
// (the plugin is waiting for a login), not an unreachable server.
func TestExecPluginTimeoutIsAuthExpired(t *testing.T) {
	srv := versionServer(t, 200, 0)
	user := `    exec:
      apiVersion: client.authentication.k8s.io/v1
      command: /bin/sh
      args: ["-c", "sleep 5"]
      interactiveMode: Never`
	m := newMgr(t, &recorder{}, ManagerOptions{ProbeTimeout: 300 * time.Millisecond},
		writeKubeconfig(t, "hang", srv.URL, user))
	_, err := m.Connect(context.Background(), "hang")
	if ae := apierr.As(err); ae.Code != apierr.AuthExpired {
		t.Fatalf("err = %v", err)
	}
	if m.List()[0].State != AuthExpired || len(m.retryDelays("hang")) != 0 {
		t.Fatalf("state %v delays %v", m.List()[0].State, m.retryDelays("hang"))
	}
}

func TestConnectDoesNotBlockOtherClusters(t *testing.T) {
	hang := versionServer(t, 200, 10*time.Second)
	ok := versionServer(t, 200, 0)
	m := newMgr(t, &recorder{}, ManagerOptions{ProbeTimeout: time.Second},
		writeKubeconfig(t, "hang", hang.URL, tokenUser), writeKubeconfig(t, "ok", ok.URL, tokenUser))

	go func() { _, _ = m.Connect(context.Background(), "hang") }()
	waitFor(t, func() bool {
		for _, i := range m.List() {
			if i.ID == "hang" && i.State == Connecting {
				return true
			}
		}
		return false
	})
	if _, err := m.Connect(context.Background(), "ok"); err != nil {
		t.Fatal(err)
	}
	for _, i := range m.List() {
		if i.ID == "hang" && i.State != Connecting {
			t.Fatalf("hang state = %v, want connecting", i.State)
		}
		if i.ID == "ok" && i.State != Ready {
			t.Fatalf("ok state = %v", i.State)
		}
	}
}

func TestTagsAppearInInfo(t *testing.T) {
	cfg := &config.Config{}
	cfg.SetTags("t", config.ClusterTags{Production: true, ReadOnly: true})
	m := NewManager(cfg, []string{writeKubeconfig(t, "t", "https://127.0.0.1:1", tokenUser)}, nil, ManagerOptions{})
	defer m.Close()
	if got := m.List()[0].Tags; !got.Production || !got.ReadOnly {
		t.Fatalf("tags = %+v", got)
	}
}

func TestMarkDegradedAndReload(t *testing.T) {
	stub := func(Context) (*Conn, error) { return &Conn{}, nil }
	rec := &recorder{}
	a := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	b := writeKubeconfig(t, "b", "https://127.0.0.1:2", tokenUser)
	m := newMgr(t, rec, ManagerOptions{Connector: stub}, a, b, filepath.Join(t.TempDir(), "missing"))
	if len(m.List()) != 2 {
		t.Fatalf("missing source must not add rows: %+v", m.List())
	}
	conn, _ := m.Connect(context.Background(), "a")
	m.MarkDegraded("a", "slow")
	if i := m.List()[0]; i.State != Degraded || i.Message != "slow" {
		t.Fatalf("info = %+v", i)
	}
	// Unchanged context keeps its connection across Reload.
	m.Reload()
	if c, ok := m.Get("a"); !ok || c != conn {
		t.Fatal("connection should survive Reload")
	}
	// Corrupt a: last-known row stays, flagged invalid.
	if err := os.WriteFile(a, []byte("::: not yaml :::\n\t"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.Reload()
	var ia Info
	for _, i := range m.List() {
		if i.ID == "a" {
			ia = i
		}
	}
	if !ia.Invalid || ia.Message == "" {
		t.Fatalf("a = %+v", ia)
	}
	// Remove b: dropped.
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	m.Reload()
	for _, i := range m.List() {
		if i.ID == "b" {
			t.Fatal("b should be gone")
		}
	}
}

func TestHealthExecPluginHangIsBounded(t *testing.T) {
	srv := versionServer(t, 200, 0)
	user := `    exec:
      apiVersion: client.authentication.k8s.io/v1
      command: /bin/sh
      args: ["-c", "sleep 5"]
      interactiveMode: Never`
	m := newMgr(t, &recorder{}, ManagerOptions{ProbeTimeout: 300 * time.Millisecond, BackoffMin: time.Hour},
		writeKubeconfig(t, "hang", srv.URL, user), writeKubeconfig(t, "ok", srv.URL, tokenUser))
	done := make(chan error, 1)
	go func() { _, err := m.Connect(context.Background(), "hang"); done <- err }()
	if _, err := m.Connect(context.Background(), "ok"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if ae := apierr.As(err); ae.Code != apierr.AuthExpired {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Connect not bounded")
	}
}

func TestConnectAfterCloseDoesNotResurrect(t *testing.T) {
	rec := &recorder{}
	release := make(chan struct{})
	started := make(chan struct{})
	m := NewManager(&config.Config{}, []string{writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)}, rec.emit,
		ManagerOptions{Connector: func(Context) (*Conn, error) {
			close(started)
			<-release
			return &Conn{}, nil
		}})
	done := make(chan error, 1)
	go func() { _, err := m.Connect(context.Background(), "a"); done <- err }()
	<-started
	m.Close()
	n := len(rec.states())
	close(release)
	err := <-done
	if ae := apierr.As(err); ae.Code != apierr.Internal {
		t.Fatalf("err = %v", err)
	}
	if _, ok := m.Get("a"); ok || m.List()[0].State != Disconnected || len(rec.states()) != n {
		t.Fatalf("resurrected: %+v events %d->%d", m.List(), n, len(rec.states()))
	}
}

func TestMarkAuthExpiredDropsConnAndRunsHooks(t *testing.T) {
	rec := &recorder{}
	var dials int
	m := newMgr(t, rec, ManagerOptions{Connector: func(Context) (*Conn, error) { dials++; return &Conn{}, nil }},
		writeKubeconfig(t, "ok", "https://unused.invalid", tokenUser))
	id := m.List()[0].ID
	var hooked []*Conn
	m.OnDisconnect(func(id string, c *Conn) {
		// Hooks run without the manager lock: this must not deadlock.
		if _, ok := m.Get(id); ok {
			t.Error("Get true in hook")
		}
		hooked = append(hooked, c)
	})

	m.MarkAuthExpired(id, &Conn{}, "ignored: not connected")
	if len(hooked) != 0 {
		t.Fatal("hook ran for a cluster that was not connected")
	}

	conn, err := m.Connect(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	m.MarkAuthExpired(id, &Conn{}, "stale") // not the current Conn: no-op
	if m.List()[0].State != Ready || len(hooked) != 0 {
		t.Fatalf("stale conn expired the cluster: %+v", m.List()[0])
	}
	m.MarkAuthExpired(id, conn, "token expired")
	m.MarkAuthExpired(id, conn, "again") // idempotent

	if len(hooked) != 1 || hooked[0] != conn {
		t.Fatalf("hooks = %v", hooked)
	}
	info := m.List()[0]
	if info.State != AuthExpired || info.Message != "token expired" {
		t.Fatalf("info = %+v", info)
	}
	if _, ok := m.Get(id); ok {
		t.Fatal("Conn not dropped")
	}
}

func TestMarkAuthExpiredIgnoresReportFromReplacedConn(t *testing.T) {
	m := newMgr(t, &recorder{}, ManagerOptions{Connector: func(Context) (*Conn, error) { return &Conn{}, nil }},
		writeKubeconfig(t, "ok", "https://unused.invalid", tokenUser))
	id := m.List()[0].ID
	a, err := m.Connect(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	m.MarkDegraded(id, "flaky") // Degraded: Connect dials again
	b, err := m.Connect(t.Context(), id)
	if err != nil || a == b {
		t.Fatalf("reconnect = %p %p, %v", a, b, err)
	}
	m.MarkAuthExpired(id, a, "late 401 from the old connection")
	if got, ok := m.Get(id); !ok || got != b || m.List()[0].State != Ready {
		t.Fatalf("new connection was expired: %+v", m.List()[0])
	}
}

func TestReloadRunsDisconnectHooksForDroppedConns(t *testing.T) {
	a := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	b := writeKubeconfig(t, "b", "https://127.0.0.1:2", tokenUser)
	c := writeKubeconfig(t, "c", "https://127.0.0.1:3", tokenUser)
	m := newMgr(t, &recorder{}, ManagerOptions{Connector: func(Context) (*Conn, error) { return &Conn{}, nil }}, a, b, c)
	conns := map[string]*Conn{}
	for _, id := range []string{"a", "b", "c"} {
		conn, err := m.Connect(t.Context(), id)
		require.NoError(t, err)
		conns[id] = conn
	}
	dropped := map[string]*Conn{}
	m.OnDisconnect(func(id string, conn *Conn) {
		// No manager lock is held, and the old connection is already gone.
		_, live := m.Get(id)
		assert.False(t, live, id)
		dropped[id] = conn
	})

	// a's server changes, b is removed, c is unchanged.
	body, err := os.ReadFile(a)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(a, bytes.ReplaceAll(body, []byte(":1,"), []byte(":9,")), 0o600))
	require.NoError(t, os.Remove(b))
	m.Reload()

	require.Len(t, dropped, 2)
	assert.Same(t, conns["a"], dropped["a"])
	assert.Same(t, conns["b"], dropped["b"])
	got, ok := m.Get("c")
	require.True(t, ok)
	assert.Same(t, conns["c"], got)
}

func TestConnectRunsDisconnectHooksForReplacedConn(t *testing.T) {
	for name, dialErr := range map[string]error{"replaced": nil, "lost": errors.New("connection refused")} {
		t.Run(name, func(t *testing.T) {
			var fail atomic.Bool
			m := newMgr(t, &recorder{}, ManagerOptions{
				Clock: testingclock.NewFakeClock(time.Unix(1000, 0)),
				Connector: func(Context) (*Conn, error) {
					if fail.Load() {
						return nil, dialErr
					}
					return &Conn{}, nil
				},
			}, writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser))
			var dropped []*Conn
			m.OnDisconnect(func(id string, c *Conn) {
				m.Has(id) // no manager lock is held
				dropped = append(dropped, c)
			})
			old, err := m.Connect(t.Context(), "a")
			require.NoError(t, err)
			require.Empty(t, dropped)

			m.MarkDegraded("a", "slow")
			fail.Store(dialErr != nil)
			_, err = m.Connect(t.Context(), "a")
			assert.Equal(t, dialErr == nil, err == nil, "%v", err)
			require.Len(t, dropped, 1)
			assert.Same(t, old, dropped[0])
		})
	}
}
