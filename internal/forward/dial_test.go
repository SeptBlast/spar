package forward

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/streaming/pkg/httpstream"
	"k8s.io/streaming/pkg/httpstream/spdy"

	"github.com/SeptBlast/spar/internal/apierr"
)

func servePod(t *testing.T) httpstream.NewStreamHandler {
	return func(s httpstream.Stream, replySent <-chan struct{}) error {
		go func() {
			<-replySent
			defer func() { _ = s.Close() }()
			if s.Headers().Get(corev1.StreamType) != corev1.StreamTypeData {
				return
			}
			line, err := bufio.NewReader(s).ReadString('\n')
			if err == nil && line == "big\n" {
				chunk := make([]byte, 32<<10)
				for range bigChunks {
					if _, err := s.Write(chunk); err != nil {
						return
					}
				}
			} else if err == nil {
				_, _ = fmt.Fprintf(s, "%s:%s", s.Headers().Get(corev1.PortHeader), line)
			}
		}()
		return nil
	}
}

// tunnelForwarder answers the port-forward subresource the way a current API
// server does, with SPDY tunnelled over a websocket.
func tunnelForwarder(t *testing.T) http.HandlerFunc {
	upgrader := websocket.Upgrader{Subprotocols: []string{"SPDY/3.1+portforward.k8s.io"}}
	return func(w http.ResponseWriter, req *http.Request) {
		ws, err := upgrader.Upgrade(w, req, nil)
		if err != nil {
			t.Error(err)
			return
		}
		conn, err := spdy.NewServerConnection(portforward.NewTunnelingConnection("server", ws), servePod(t))
		if err != nil {
			t.Error(err)
			return
		}
		<-conn.CloseChan()
	}
}

// podForwarder answers the port-forward subresource as an API server without
// websocket tunnelling does, so Dial falls back to SPDY.
func podForwarder(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/api/v1/namespaces/ns/pods/web-1/portforward" || req.Method != http.MethodPost {
			http.Error(w, "no websockets here", http.StatusBadRequest)
			return
		}
		if _, err := httpstream.Handshake(req, w, []string{"portforward.k8s.io"}); err != nil {
			t.Error(err)
			return
		}
		conn := spdy.NewResponseUpgrader().UpgradeResponse(w, req, servePod(t))
		if conn != nil {
			<-conn.CloseChan()
		}
	}
}

type dialUpstream struct {
	cfg  *rest.Config
	kube kubernetes.Interface
}

func (u dialUpstream) Resolve(context.Context, Backend) (Backend, error) {
	return Backend{Pod: "web-1", Port: 8080}, nil
}

func (u dialUpstream) Dial(ctx context.Context, b Backend) (httpstream.Connection, error) {
	return Dial(ctx, u.cfg, u.kube, "ns", b.Pod)
}

func TestForwardThroughTheRealDialer(t *testing.T) {
	srv := httptest.NewServer(podForwarder(t))
	t.Cleanup(srv.Close)
	cfg := &rest.Config{Host: srv.URL}
	kube, err := kubernetes.NewForConfig(cfg)
	require.NoError(t, err)
	m, r := newTestManager(t)
	u := dialUpstream{cfg, kube}
	f, err := m.Start(context.Background(), request("c1"), "", u, Backend{Pod: "web-1", Port: 8080})
	require.NoError(t, err)
	r.waitFor(t, activeOn("web-1"))
	for range 3 { // streams are multiplexed over one connection
		assertReply(t, f.Address, "8080:hi\n")
	}
	assert.Equal(t, Active, m.List()[0].State)
}

// freezingProxy forwards TCP until freeze: the connections open by then keep
// their sockets but nothing passes, as after a network change.
type freezingProxy struct {
	addr string
	mu   sync.Mutex
	// frozen flags, and a channel closed when the client closes its end.
	frozen []*atomic.Bool
	closed []chan struct{}
}

func newFreezingProxy(t *testing.T, backend string) *freezingProxy {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	var conns []net.Conn
	p := &freezingProxy{addr: ln.Addr().String()}
	t.Cleanup(func() {
		_ = ln.Close()
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	pipe := func(dst, src net.Conn, frozen *atomic.Bool, done chan struct{}) {
		buf := make([]byte, 4096)
		for {
			n, err := src.Read(buf)
			if n > 0 && !frozen.Load() {
				_, _ = dst.Write(buf[:n])
			}
			if err != nil {
				break
			}
		}
		if done != nil {
			close(done)
		}
		if !frozen.Load() {
			_ = dst.Close()
		}
	}
	go func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			server, err := net.Dial("tcp4", backend)
			if err != nil {
				_ = client.Close()
				continue
			}
			frozen, done := &atomic.Bool{}, make(chan struct{})
			p.mu.Lock()
			conns = append(conns, client, server)
			p.frozen, p.closed = append(p.frozen, frozen), append(p.closed, done)
			p.mu.Unlock()
			go pipe(server, client, frozen, done)
			go pipe(client, server, frozen, nil)
		}
	}()
	return p
}

// freeze freezes the open connections and returns the last one's channel.
func (p *freezingProxy) freeze() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, f := range p.frozen {
		f.Store(true)
	}
	return p.closed[len(p.closed)-1]
}

func TestFrozenUpstreamIsReplaced(t *testing.T) {
	for name, handler := range map[string]func(*testing.T) http.HandlerFunc{"websocket": tunnelForwarder, "spdy": podForwarder} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(handler(t))
			t.Cleanup(srv.Close)
			proxy := newFreezingProxy(t, strings.TrimPrefix(srv.URL, "http://"))
			cfg := &rest.Config{Host: "http://" + proxy.addr}
			kube, err := kubernetes.NewForConfig(cfg)
			require.NoError(t, err)
			r := &recorder{}
			m := NewManager(r.emit, Options{StreamTimeout: 300 * time.Millisecond, BackoffMin: 5 * time.Millisecond, CheckInterval: time.Hour})
			t.Cleanup(func() { m.Close() })
			f, err := m.Start(context.Background(), request("c1"), "", dialUpstream{cfg, kube}, Backend{Pod: "web-1", Port: 8080})
			require.NoError(t, err)
			r.waitFor(t, activeOn("web-1"))
			assertReply(t, f.Address, "8080:hi\n")

			closed := proxy.freeze()
			// The connection that finds it out is served by the new one.
			assertReply(t, f.Address, "8080:hi\n")
			r.waitFor(t, func(e Forward) bool { return e.State == Reconnecting })
			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				t.Error("the dead connection's socket was left open")
			}
		})
	}
}

func TestDialTypesARefusedUpgrade(t *testing.T) {
	for status, want := range map[int]apierr.Code{
		http.StatusUnauthorized: apierr.AuthExpired, http.StatusForbidden: apierr.Forbidden, http.StatusNotFound: apierr.NotFound,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"no pods/portforward for you","code":`+fmt.Sprint(status)+`}`)
		}))
		cfg := &rest.Config{Host: srv.URL}
		kube, err := kubernetes.NewForConfig(cfg)
		require.NoError(t, err)

		_, err = Dial(context.Background(), cfg, kube, "ns", "web-1")
		require.Error(t, err)
		assert.Equal(t, want, apierr.As(err).Code, "%d: %v", status, err)
		assert.Contains(t, err.Error(), "no pods/portforward for you")

		if want == apierr.Forbidden {
			m, r := newTestManager(t)
			_, err := m.Start(context.Background(), request("c1"), "", dialUpstream{cfg, kube}, Backend{Pod: "web-1", Port: 8080})
			require.NoError(t, err)
			r.waitFor(t, func(e Forward) bool { return e.State == Failed })
		}
		srv.Close()
	}
}

// bigChunks of 32 KiB make a download that outlasts many stream timeouts.
const bigChunks = 256

func TestSlowDownloadSurvivesANewConnection(t *testing.T) {
	for name, handler := range map[string]func(*testing.T) http.HandlerFunc{"websocket": tunnelForwarder, "spdy": podForwarder} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(handler(t))
			t.Cleanup(srv.Close)
			cfg := &rest.Config{Host: srv.URL}
			kube, err := kubernetes.NewForConfig(cfg)
			require.NoError(t, err)
			r := &recorder{}
			m := NewManager(r.emit, Options{StreamTimeout: 200 * time.Millisecond, BackoffMin: 5 * time.Millisecond, CheckInterval: time.Hour})
			t.Cleanup(func() { m.Close() })
			f, err := m.Start(context.Background(), request("c1"), "", dialUpstream{cfg, kube}, Backend{Pod: "web-1", Port: 8080})
			require.NoError(t, err)
			r.waitFor(t, activeOn("web-1"))

			slow, err := net.Dial("tcp4", f.Address)
			require.NoError(t, err)
			defer func() { _ = slow.Close() }()
			_, err = io.WriteString(slow, "big\n")
			require.NoError(t, err)
			got := make(chan int, 1)
			started := make(chan struct{})
			go func() {
				buf := make([]byte, 32<<10)
				total := 0
				for {
					n, err := slow.Read(buf)
					if total == 0 && n > 0 {
						close(started)
					}
					total += n
					if err != nil {
						got <- total
						return
					}
					time.Sleep(10 * time.Millisecond) // about 3 MB/s
				}
			}()
			<-started
			time.Sleep(300 * time.Millisecond) // let the data queue up
			// Each new connection must be served and cost the download nothing.
			for range 6 {
				assertReply(t, f.Address, "8080:hi\n")
			}
			select {
			case total := <-got:
				assert.Equal(t, bigChunks*32<<10, total, "download cut short")
			case <-time.After(30 * time.Second):
				t.Fatal("download did not end")
			}
		})
	}
}

func TestStalledRefusalDoesNotLeakTheSocket(t *testing.T) {
	gone := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost {
			http.Error(w, "no websockets here", http.StatusBadRequest)
			return
		}
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.Close() }()
		// A refusal whose body never arrives.
		_, _ = io.WriteString(conn, "HTTP/1.1 403 Forbidden\r\nContent-Length: 100\r\n\r\n")
		_, _ = conn.Read(make([]byte, 1))
		gone <- struct{}{}
	}))
	t.Cleanup(srv.Close)
	cfg := &rest.Config{Host: srv.URL}
	kube, err := kubernetes.NewForConfig(cfg)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	_, err = Dial(ctx, cfg, kube, "ns", "web-1")
	require.Error(t, err)
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Fatal("the socket was left open")
	}
}

// The server may send SPDY frames in the same packet as its 101 response.
func TestDialKeepsFramesSentWithTheUpgradeResponse(t *testing.T) {
	// A SPDY/3 PING with the server's id 2, which the client must echo.
	ping := []byte{0x80, 0x03, 0x00, 0x06, 0x00, 0x00, 0x00, 0x04, 0x00, 0x00, 0x00, 0x02}
	echoed := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost {
			http.Error(w, "no websockets here", http.StatusBadRequest)
			return
		}
		sock, buf, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = sock.Close() }()
		resp := "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: SPDY/3.1\r\n" +
			"X-Stream-Protocol-Version: portforward.k8s.io\r\n\r\n"
		if _, err := sock.Write(append([]byte(resp), ping...)); err != nil {
			t.Error(err)
			return
		}
		_ = sock.SetReadDeadline(time.Now().Add(3 * time.Second))
		got := make([]byte, len(ping))
		for {
			// The client's own pings are the same size.
			if _, err := io.ReadFull(buf, got); err != nil {
				echoed <- err
				return
			}
			if bytes.Equal(got, ping) {
				echoed <- nil
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	cfg := &rest.Config{Host: srv.URL}
	kube, err := kubernetes.NewForConfig(cfg)
	require.NoError(t, err)
	conn, err := Dial(context.Background(), cfg, kube, "ns", "web-1")
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, <-echoed, "the frame sent with the response was lost")
}
