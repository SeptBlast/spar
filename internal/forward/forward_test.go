package forward

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/streaming/pkg/httpstream"

	"github.com/SeptBlast/spar/internal/apierr"
)

// fakeStream is one side of a port-forward stream.
type fakeStream struct {
	io.Reader
	w       io.Writer
	closers []io.Closer
}

func (s *fakeStream) Write(p []byte) (int, error) { return s.w.Write(p) }
func (s *fakeStream) Close() error                { return nil } // half-close
func (s *fakeStream) Reset() error {
	for _, c := range s.closers {
		_ = c.Close()
	}
	return nil
}
func (s *fakeStream) Headers() http.Header { return nil }
func (s *fakeStream) Identifier() uint32   { return 0 }

// fakeConn is a connection to a pod that answers each line with
// "<pod>:<port>:<line>". With refuse set it reports that nothing listens.
type fakeConn struct {
	pod    string
	refuse atomic.Bool
	once   sync.Once
	closed chan bool
}

func newFakeConn(pod string) *fakeConn { return &fakeConn{pod: pod, closed: make(chan bool)} }

func (c *fakeConn) CreateStream(h http.Header) (httpstream.Stream, error) {
	select {
	case <-c.closed:
		return nil, errors.New("connection closed")
	default:
	}
	if h.Get(corev1.StreamType) == corev1.StreamTypeError {
		msg := ""
		if c.refuse.Load() {
			msg = "connection refused"
		}
		return &fakeStream{Reader: strings.NewReader(msg), w: io.Discard}, nil
	}
	toPod, fromLocal := io.Pipe()
	fromPod, toLocal := io.Pipe()
	port := h.Get(corev1.PortHeader)
	go func() {
		defer func() { _ = toLocal.Close() }()
		if c.refuse.Load() {
			return
		}
		line, err := bufio.NewReader(toPod).ReadString('\n')
		if err == nil {
			_, _ = fmt.Fprintf(toLocal, "%s:%s:%s", c.pod, port, line)
		}
	}()
	return &fakeStream{Reader: fromPod, w: fromLocal, closers: []io.Closer{fromPod, fromLocal}}, nil
}

func (c *fakeConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}
func (c *fakeConn) CloseChan() <-chan bool             { return c.closed }
func (c *fakeConn) SetIdleTimeout(time.Duration)       {}
func (c *fakeConn) RemoveStreams(...httpstream.Stream) {}

// fakeUpstream serves the backend it is told to.
type fakeUpstream struct {
	mu      sync.Mutex
	backend Backend
	err     error // from Resolve
	dialErr error
	refuse  bool
	// gate, when set, blocks Dial until closed.
	gate  chan struct{}
	conns []*fakeConn
	dials int
}

func upstreamFor(pod string) *fakeUpstream {
	return &fakeUpstream{backend: Backend{Pod: pod, Port: 80}}
}

func (u *fakeUpstream) set(f func(u *fakeUpstream)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	f(u)
}

func (u *fakeUpstream) Resolve(context.Context, Backend) (Backend, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.backend, u.err
}

func (u *fakeUpstream) Dial(ctx context.Context, b Backend) (httpstream.Connection, error) {
	u.mu.Lock()
	u.dials++
	gate, err := u.gate, u.dialErr
	u.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err != nil {
		return nil, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	c := newFakeConn(b.Pod)
	c.refuse.Store(u.refuse)
	u.conns = append(u.conns, c)
	return c, nil
}

func (u *fakeUpstream) last() *fakeConn {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.conns[len(u.conns)-1]
}

type recorder struct {
	mu  sync.Mutex
	evs []Forward
}

func (r *recorder) emit(f Forward) {
	r.mu.Lock()
	r.evs = append(r.evs, f)
	r.mu.Unlock()
}

func (r *recorder) all() []Forward {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Forward(nil), r.evs...)
}

// waitFor waits for an event matching pred.
func (r *recorder) waitFor(t *testing.T, pred func(Forward) bool) Forward {
	t.Helper()
	var got Forward
	require.Eventually(t, func() bool {
		for _, f := range r.all() {
			if pred(f) {
				got = f
				return true
			}
		}
		return false
	}, 5*time.Second, 5*time.Millisecond, "events: %+v", r.all())
	return got
}

func activeOn(pod string) func(Forward) bool {
	return func(f Forward) bool { return f.State == Active && f.Pod == pod }
}

func newTestManager(t *testing.T) (*Manager, *recorder) {
	t.Helper()
	r := &recorder{}
	m := NewManager(r.emit, Options{
		CheckInterval: 10 * time.Millisecond, BackoffMin: 5 * time.Millisecond,
		BackoffMax: 20 * time.Millisecond, ConnectWait: 2 * time.Second,
	})
	t.Cleanup(func() { m.Close() })
	return m, r
}

func request(cluster string) Request {
	return Request{Cluster: cluster, Namespace: "ns", Kind: KindService, Name: "web", Port: "80"}
}

func start(t *testing.T, m *Manager, u *fakeUpstream) Forward {
	t.Helper()
	f, err := m.Start(context.Background(), request("c1"), "", u, u.backend)
	require.NoError(t, err)
	return f
}

// roundTrip sends one line to addr and returns the reply, "" when the
// connection is closed without one.
func roundTrip(addr string) (string, error) {
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return "", err
	}
	defer func() { _ = c.Close() }()
	if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return "", err
	}
	if _, err := io.WriteString(c, "hi\n"); err != nil {
		return "", nil //nolint:nilerr // closed before the write
	}
	b, _ := io.ReadAll(c)
	return string(b), nil
}

func assertReply(t *testing.T, addr, want string) {
	t.Helper()
	got, err := roundTrip(addr)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestForwardServesOnLoopbackOnly(t *testing.T) {
	m, r := newTestManager(t)
	f := start(t, m, upstreamFor("a"))
	assert.Equal(t, Starting, f.State)
	assert.Equal(t, fmt.Sprintf("127.0.0.1:%d", f.LocalPort), f.Address)
	r.waitFor(t, activeOn("a"))
	assertReply(t, f.Address, "a:80:hi\n")

	ifaces, err := net.InterfaceAddrs()
	require.NoError(t, err)
	for _, a := range ifaces {
		n, ok := a.(*net.IPNet)
		if !ok || n.IP.IsLoopback() || n.IP.To4() == nil {
			continue
		}
		c, err := net.DialTimeout("tcp4", net.JoinHostPort(n.IP.String(), fmt.Sprint(f.LocalPort)), 200*time.Millisecond)
		if err == nil {
			_ = c.Close()
		}
		assert.Error(t, err, "reachable on %s", n.IP)
	}
}

func TestReplacedPodKeepsTheLocalPort(t *testing.T) {
	m, r := newTestManager(t)
	u := upstreamFor("a")
	f := start(t, m, u)
	r.waitFor(t, activeOn("a"))

	u.set(func(u *fakeUpstream) { u.backend = Backend{Pod: "b", Port: 80} })
	got := r.waitFor(t, activeOn("b"))
	assert.Equal(t, f.Address, got.Address)
	r.waitFor(t, func(e Forward) bool { return e.State == Reconnecting && e.Reason == "pod a was replaced" })
	assertReply(t, f.Address, "b:80:hi\n")
}

func TestBrokenStreamReconnects(t *testing.T) {
	m, r := newTestManager(t)
	u := upstreamFor("a")
	f := start(t, m, u)
	r.waitFor(t, activeOn("a"))

	require.NoError(t, u.last().Close())
	r.waitFor(t, func(e Forward) bool {
		return e.State == Reconnecting && strings.Contains(e.Reason, "lost the connection")
	})
	require.Eventually(t, func() bool {
		got, err := roundTrip(f.Address)
		return err == nil && got == "a:80:hi\n"
	}, 5*time.Second, 10*time.Millisecond)
}

func TestConnectionDuringReconnectWaitsForTheBackend(t *testing.T) {
	m, r := newTestManager(t)
	u := upstreamFor("a")
	u.gate = make(chan struct{})
	f := start(t, m, u)

	reply := make(chan string, 1)
	go func() {
		got, _ := roundTrip(f.Address)
		reply <- got
	}()
	select {
	case got := <-reply:
		t.Fatalf("answered without a backend: %q", got)
	case <-time.After(100 * time.Millisecond):
	}
	close(u.gate)
	r.waitFor(t, activeOn("a"))
	assert.Equal(t, "a:80:hi\n", <-reply)
}

func TestNoBackendClosesTheConnectionAndKeepsThePort(t *testing.T) {
	r := &recorder{}
	m := NewManager(r.emit, Options{BackoffMin: 5 * time.Millisecond, ConnectWait: 20 * time.Millisecond})
	defer m.Close()
	u := upstreamFor("a")
	u.dialErr = apierr.New(apierr.Unreachable, "no route")
	f := start(t, m, u)
	r.waitFor(t, func(e Forward) bool { return e.State == Reconnecting && e.Reason == "no route" })
	assertReply(t, f.Address, "")
	assert.Len(t, m.List(), 1)
}

func TestRemoteErrorIsReported(t *testing.T) {
	m, r := newTestManager(t)
	u := upstreamFor("a")
	u.refuse = true
	f := start(t, m, u)
	r.waitFor(t, activeOn("a"))
	assertReply(t, f.Address, "")
	r.waitFor(t, func(e Forward) bool { return e.State == Active && e.Reason == "connection refused" })
}

func TestForbiddenEndsTheForward(t *testing.T) {
	m, r := newTestManager(t)
	u := upstreamFor("a")
	u.dialErr = apierr.New(apierr.Forbidden, "no pods/portforward")
	f := start(t, m, u)
	got := r.waitFor(t, func(e Forward) bool { return e.State == Failed })
	assert.Equal(t, "no pods/portforward", got.Reason)
	require.Eventually(t, func() bool {
		_, err := roundTrip(f.Address)
		return err != nil
	}, time.Second, 5*time.Millisecond, "still listening")
	require.Len(t, m.List(), 1)
	_, err := m.Stop(f.ID, "stopped")
	require.NoError(t, err)
	assert.Empty(t, m.List())
}

func TestStopFreesThePortAndSilencesEvents(t *testing.T) {
	m, r := newTestManager(t)
	u := upstreamFor("a")
	f := start(t, m, u)
	other, err := m.Start(context.Background(), request("c2"), "", u, u.backend)
	require.NoError(t, err)
	r.waitFor(t, activeOn("a"))

	stopped := m.StopCluster("c1", "gone")
	require.Len(t, stopped, 1)
	assert.Equal(t, Stopped, stopped[0].State)
	assert.Equal(t, "gone", stopped[0].Reason)
	_, err = roundTrip(f.Address)
	require.Error(t, err, "port still open")
	require.Len(t, m.List(), 1)
	assert.Equal(t, other.ID, m.List()[0].ID)

	m.Close()
	ended := map[string]bool{}
	for _, e := range r.all() {
		assert.False(t, ended[e.ID], "event after stopped: %+v", e)
		ended[e.ID] = e.State == Stopped
	}
	_, err = m.Start(context.Background(), request("c1"), "", u, u.backend)
	require.Error(t, err)
}

func TestLocalPortInUse(t *testing.T) {
	m, _ := newTestManager(t)
	// A program on the wildcard address, which macOS would let us shadow.
	ln, err := net.Listen("tcp4", "0.0.0.0:0")
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	req := request("c1")
	req.LocalPort = ln.Addr().(*net.TCPAddr).Port
	_, err = m.Start(context.Background(), req, "", upstreamFor("a"), Backend{Pod: "a", Port: 80})
	require.Error(t, err)
	assert.Equal(t, apierr.Conflict, apierr.As(err).Code)
	assert.Contains(t, err.Error(), "already in use")
	assert.Empty(t, m.List())
}

func TestForwardCapAndSavedOnce(t *testing.T) {
	m, _ := newTestManager(t)
	u := upstreamFor("a")
	_, err := m.Start(context.Background(), request("c1"), "s1", u, u.backend)
	require.NoError(t, err)
	_, err = m.Start(context.Background(), request("c1"), "s1", u, u.backend)
	require.Error(t, err)
	assert.Equal(t, apierr.Conflict, apierr.As(err).Code)
	for range MaxForwards - 1 {
		start(t, m, u)
	}
	_, err = m.Start(context.Background(), request("c1"), "", u, u.backend)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too many port-forwards")
}

func TestStoppedAndFailedAreFinal(t *testing.T) {
	r := &recorder{}
	m := NewManager(r.emit, Options{})
	for _, final := range []State{Stopped, Failed} {
		// As between stop() recording the state and cancelling the context.
		f := &running{m: m, ctx: context.Background(), changed: make(chan struct{})}
		f.update(func(i *Forward) { i.State = final })
		_, ok := f.activate(newFakeConn("a"), Backend{Pod: "a"})
		assert.False(t, ok, "activated after %s", final)
		got := f.update(func(i *Forward) { i.State = Reconnecting })
		assert.Equal(t, final, got.State)
	}
	f := &running{m: m, ctx: context.Background()}
	f.update(func(i *Forward) { i.State = Failed })
	assert.Equal(t, Stopped, f.update(func(i *Forward) { i.State = Stopped }).State)
}

func TestNoEventFollowsStopped(t *testing.T) {
	m, r := newTestManager(t)
	u := upstreamFor("a")
	for range 500 {
		f := start(t, m, u)
		_, err := m.Stop(f.ID, "stopped")
		require.NoError(t, err)
	}
	m.Close()
	m.Wait()
	ended := map[string]bool{}
	for _, e := range r.all() {
		require.False(t, ended[e.ID], "event after stopped: %+v", e)
		ended[e.ID] = e.State == Stopped
	}
}

func TestFailedForwardsDoNotUseTheCapAndAreReplaced(t *testing.T) {
	m, r := newTestManager(t)
	bad := upstreamFor("a")
	bad.dialErr = apierr.New(apierr.Forbidden, "denied")
	failed := func(savedID string) Forward {
		f, err := m.Start(context.Background(), request("c1"), savedID, bad, bad.backend)
		require.NoError(t, err)
		r.waitFor(t, func(e Forward) bool { return e.ID == f.ID && e.State == Failed })
		return f
	}
	first := failed("s1")
	for range MaxForwards {
		failed("")
	}
	u := upstreamFor("a")
	again, err := m.Start(context.Background(), request("c1"), "s1", u, u.backend)
	require.NoError(t, err)
	r.waitFor(t, func(e Forward) bool { return e.ID == first.ID && e.State == Stopped })
	var rows []string
	for _, f := range m.List() {
		if f.SavedID == "s1" {
			rows = append(rows, f.ID)
		}
	}
	assert.Equal(t, []string{again.ID}, rows)
}

func TestWaitingConnectionCutsTheBackoffShort(t *testing.T) {
	r := &recorder{}
	m := NewManager(r.emit, Options{BackoffMin: 300 * time.Millisecond, ConnectWait: 800 * time.Millisecond})
	defer m.Close()
	u := upstreamFor("a")
	u.dialErr = apierr.New(apierr.Unreachable, "no route")
	f := start(t, m, u)
	// The third failure is followed by a 1.2s delay.
	require.Eventually(t, func() bool {
		u.mu.Lock()
		defer u.mu.Unlock()
		return u.dials == 3
	}, 5*time.Second, 5*time.Millisecond)
	time.Sleep(20 * time.Millisecond) // the third dial has returned
	u.set(func(u *fakeUpstream) { u.dialErr = nil })
	assertReply(t, f.Address, "a:80:hi\n")
}

func TestSuccessClearsTheLastError(t *testing.T) {
	m, r := newTestManager(t)
	u := upstreamFor("a")
	u.refuse = true
	f := start(t, m, u)
	r.waitFor(t, activeOn("a"))
	assertReply(t, f.Address, "")
	r.waitFor(t, func(e Forward) bool { return e.Reason == "connection refused" })
	u.last().refuse.Store(false)
	assertReply(t, f.Address, "a:80:hi\n")
	assert.Empty(t, m.List()[0].Reason)
}

type flakyListener struct {
	net.Listener
	failures atomic.Int32
}

func (l *flakyListener) Accept() (net.Conn, error) {
	if l.failures.Add(-1) >= 0 {
		return nil, &net.OpError{Op: "accept", Err: syscall.EMFILE}
	}
	return l.Listener.Accept()
}

func TestTemporaryAcceptErrorIsRetried(t *testing.T) {
	m, r := newTestManager(t)
	m.listen = func(port int) (net.Listener, error) {
		ln, err := listen(port)
		l := &flakyListener{Listener: ln}
		l.failures.Store(2)
		return l, err
	}
	f := start(t, m, upstreamFor("a"))
	r.waitFor(t, activeOn("a"))
	assertReply(t, f.Address, "a:80:hi\n")
}

// stuckUpstream resolves like a credential plugin: it ignores ctx.
type stuckUpstream struct {
	*fakeUpstream
	entered, release chan struct{}
	once             sync.Once
}

func (u *stuckUpstream) Resolve(context.Context, Backend) (Backend, error) {
	u.once.Do(func() { close(u.entered) })
	<-u.release
	return u.backend, nil
}

func TestCloseDoesNotWaitForAStuckCall(t *testing.T) {
	m, _ := newTestManager(t)
	u := &stuckUpstream{fakeUpstream: upstreamFor("a"), entered: make(chan struct{}), release: make(chan struct{})}
	f, err := m.Start(context.Background(), request("c1"), "", u, u.backend)
	require.NoError(t, err)
	<-u.entered
	done := make(chan []Forward, 1)
	go func() { done <- m.Close() }()
	select {
	case stopped := <-done:
		require.Len(t, stopped, 1)
	case <-time.After(2 * time.Second):
		t.Error("Close waited for the stuck call")
	}
	_, err = roundTrip(f.Address)
	assert.Error(t, err, "port still open")
	close(u.release)
	m.Wait()
}

func TestForbiddenReresolveEndsAnActiveForward(t *testing.T) {
	m, r := newTestManager(t)
	u := upstreamFor("a")
	f := start(t, m, u)
	r.waitFor(t, activeOn("a"))
	u.set(func(u *fakeUpstream) { u.err = apierr.New(apierr.Forbidden, "no get pods") })
	got := r.waitFor(t, func(e Forward) bool { return e.State == Failed })
	assert.Equal(t, "no get pods", got.Reason)
	require.Eventually(t, func() bool {
		select {
		case <-u.last().closed:
		default:
			return false
		}
		_, err := roundTrip(f.Address)
		return err != nil
	}, time.Second, 5*time.Millisecond, "listener or upstream still held")
}
