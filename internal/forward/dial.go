package forward

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	portforwardconst "k8s.io/apimachinery/pkg/util/portforward"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/websocket"
	"k8s.io/streaming/pkg/httpstream"
	"k8s.io/streaming/pkg/httpstream/spdy"

	"github.com/SeptBlast/spar/internal/apierr"
)

// maxErrorBody bounds what is read of a refused upgrade.
const maxErrorBody = 64 << 10

// dialed is an upstream connection whose socket Close shuts first. Closing
// only the SPDY layer leaves a dead connection's socket open for good.
type dialed struct {
	httpstream.Connection
	sock net.Conn
}

func (c dialed) Close() error {
	_ = c.sock.Close()
	_ = c.Connection.Close() // its socket is gone; this releases the streams
	return nil
}

// Dial opens a port-forward connection to a pod the way kubectl does: SPDY
// tunnelled over a websocket, falling back to plain SPDY where the API server
// or a proxy refuses the upgrade. It does what client-go's dialers do, but
// keeps the socket and types a refusal (401, 403, 404) as an *apierr.Error.
// ctx bounds the dial only.
func Dial(ctx context.Context, cfg *rest.Config, kube kubernetes.Interface, namespace, pod string) (httpstream.Connection, error) {
	cfg = rest.CopyConfig(cfg)
	cfg.Timeout = 0 // the connection outlives any one request
	u := kube.CoreV1().RESTClient().Post().Resource("pods").Namespace(namespace).Name(pod).SubResource("portforward").URL()

	// A credential plugin ignores ctx: a connection that arrives late is closed.
	type result struct {
		conn httpstream.Connection
		err  error
	}
	done := make(chan result, 1)
	go func() {
		conn, err := dialTunnel(ctx, cfg, u)
		if httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err) {
			conn, err = dialSPDY(ctx, cfg, u)
		}
		done <- result{conn, err}
	}()
	select {
	case <-ctx.Done():
		go func() {
			if r := <-done; r.err == nil {
				_ = r.conn.Close()
			}
		}()
		return nil, apierr.New(apierr.Unreachable, "port-forward to pod %s: %v", pod, ctx.Err())
	case r := <-done:
		return r.conn, r.err
	}
}

func dialTunnel(ctx context.Context, cfg *rest.Config, u *url.URL) (httpstream.Connection, error) {
	transport, holder, err := websocket.RoundTripperFor(cfg)
	if err != nil {
		return nil, apierr.New(apierr.Internal, "port-forward transport: %v", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, apierr.New(apierr.Internal, "port-forward request: %v", err)
	}
	protocol := portforwardconst.WebsocketsSPDYTunnelingPrefix + portforward.PortForwardProtocolV1Name
	ws, err := websocket.Negotiate(transport, holder, req, protocol) //nolint:bodyclose // Negotiate closes it
	if err != nil {
		return nil, err
	}
	sock := ws.NetConn()
	conn, err := spdy.NewClientConnectionWithPings(portforward.NewTunnelingConnection("portforward", ws), portforward.PingPeriod)
	if err != nil {
		_ = sock.Close()
		return nil, err
	}
	return dialed{conn, sock}, nil
}

// socketRoundTripper performs the SPDY upgrade and keeps the socket; the
// config's wrappers around it add the credentials.
type socketRoundTripper struct {
	upgrade *spdy.SpdyRoundTripper
	sock    net.Conn
	// unguard stops the dial's context from closing sock.
	unguard func() bool
}

func (rt *socketRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set(httpstream.HeaderConnection, httpstream.HeaderUpgrade)
	req.Header.Set(httpstream.HeaderUpgrade, spdy.HeaderSpdy31)
	sock, err := rt.upgrade.Dial(req)
	if err != nil {
		return nil, err
	}
	// The caller unguards once it has read what it needs of the answer: a
	// server may stall in a refusal's body.
	rt.unguard = context.AfterFunc(req.Context(), func() { _ = sock.Close() })
	br := bufio.NewReader(sock)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		_ = sock.Close()
		return nil, apierr.New(apierr.Unreachable, "port-forward upgrade: %v", err)
	}
	rt.sock = sock
	// The server may have sent SPDY frames along with its answer.
	if br.Buffered() > 0 {
		rt.sock = bufferedConn{Conn: sock, r: br}
	}
	return resp, nil
}

// bufferedConn is a socket that reads what was already taken off it first.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func dialSPDY(ctx context.Context, cfg *rest.Config, u *url.URL) (httpstream.Connection, error) {
	tlsConfig, err := rest.TLSConfigFor(cfg)
	if err != nil {
		return nil, apierr.New(apierr.Internal, "port-forward transport: %v", err)
	}
	proxy := cfg.Proxy
	if proxy == nil {
		proxy = http.ProxyFromEnvironment
	}
	upgrade, err := spdy.NewRoundTripperWithConfig(spdy.RoundTripperConfig{TLS: tlsConfig, Proxier: proxy})
	if err != nil {
		return nil, apierr.New(apierr.Internal, "port-forward transport: %v", err)
	}
	socket := &socketRoundTripper{upgrade: upgrade}
	transport, err := rest.HTTPWrappersForConfig(cfg, socket)
	if err != nil {
		return nil, apierr.New(apierr.Internal, "port-forward transport: %v", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), nil)
	if err != nil {
		return nil, apierr.New(apierr.Internal, "port-forward request: %v", err)
	}
	req.Header.Set(httpstream.HeaderProtocolVersion, portforward.PortForwardProtocolV1Name)
	defer func() {
		if socket.unguard != nil {
			socket.unguard()
		}
	}()
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	fail := func(err error) (httpstream.Connection, error) {
		if socket.sock != nil {
			_ = socket.sock.Close()
		}
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return fail(refusal(resp))
	}
	if got := resp.Header.Get(httpstream.HeaderProtocolVersion); got != portforward.PortForwardProtocolV1Name {
		return fail(apierr.New(apierr.Internal, "port-forward: the server chose protocol %q", got))
	}
	conn, err := spdy.NewClientConnectionWithPings(socket.sock, 5*time.Second)
	if err != nil {
		return fail(err)
	}
	return dialed{conn, socket.sock}, nil
}

// refusal types the answer to an upgrade that did not switch protocols.
func refusal(resp *http.Response) error {
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	msg := strings.TrimSpace(string(body))
	var status metav1.Status
	if json.Unmarshal(body, &status) == nil && status.Message != "" {
		msg = status.Message
	}
	if msg == "" || err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		msg = resp.Status
	}
	code := apierr.Internal
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		code = apierr.AuthExpired
	case http.StatusForbidden:
		code = apierr.Forbidden
	case http.StatusNotFound:
		code = apierr.NotFound
	}
	return apierr.New(code, "unable to upgrade connection: %s", msg)
}
