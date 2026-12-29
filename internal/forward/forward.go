// Package forward owns port-forwards: a 127.0.0.1 listener per forward that
// lives as long as the forward does, one upstream connection to the backing
// pod at a time, and reconnection when that pod goes away. It also stores the
// saved forwards.
package forward

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/streaming/pkg/httpstream"

	"github.com/SeptBlast/spar/internal/apierr"
)

// MaxForwards caps the running forwards of a Manager; failed ones, which hold
// nothing, do not count.
const MaxForwards = 64

// The refusals for a cap. They carry only numbers, so they are safe to audit.
var (
	TooManyForwards = fmt.Sprintf("too many port-forwards (limit %d); stop one first", MaxForwards)
	TooManySaved    = fmt.Sprintf("too many saved forwards (limit %d)", maxSaved)
)

// ErrGiveUp wrapped into an Upstream error ends the forward instead of
// retrying.
var ErrGiveUp = errors.New("giving up")

// State is where a forward is in its life.
type State string

// Forward states. Error and Stopped are final.
const (
	Starting     State = "starting"
	Active       State = "active"
	Reconnecting State = "reconnecting"
	Failed       State = "error"
	Stopped      State = "stopped"
)

// The kinds a forward can target.
const (
	KindPod         = "Pod"
	KindService     = "Service"
	KindDeployment  = "Deployment"
	KindStatefulSet = "StatefulSet"
)

// Target is what a forward points at.
type Target struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	// Kind is Pod, Service, Deployment or StatefulSet.
	Kind string `json:"kind"`
	Name string `json:"name"`
	// Port is the remote port by number or name: a Service port for a
	// Service, a container port otherwise.
	Port string `json:"port"`
}

// Request asks for a forward.
type Request struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Port      string `json:"port"`
	// LocalPort is the port on 127.0.0.1; 0 picks a free one.
	LocalPort int `json:"localPort"`
}

// Target is the request without its local port.
func (r Request) Target() Target {
	return Target{Cluster: r.Cluster, Namespace: r.Namespace, Kind: r.Kind, Name: r.Name, Port: r.Port}
}

// Forward is a running (or failed) forward as the UI sees it.
type Forward struct {
	ID string `json:"id"`
	Target
	LocalPort int `json:"localPort"`
	// Address is the local address, always on 127.0.0.1.
	Address string `json:"address"`
	// Pod and PodPort are the current or last backend.
	Pod     string `json:"pod"`
	PodPort int    `json:"podPort"`
	State   State  `json:"state"`
	// Reason says why it is reconnecting, failed or stopped; on an active
	// forward it is the last connection error.
	Reason string `json:"reason,omitempty"`
	// SavedID is the saved forward this was started from.
	SavedID string `json:"savedId,omitempty"`
}

// Backend is the pod and port a forward connects to.
type Backend struct {
	Pod  string
	UID  types.UID
	Port int
}

// Upstream reaches the cluster for one forward.
type Upstream interface {
	// Resolve picks the backend, keeping prefer (zero at first) while it is
	// still usable. Errors are *apierr.Error.
	Resolve(ctx context.Context, prefer Backend) (Backend, error)
	// Dial opens a port-forward connection to b.
	Dial(ctx context.Context, b Backend) (httpstream.Connection, error)
}

// Options tunes a Manager; zero values select the defaults.
type Options struct {
	CheckInterval time.Duration // how often the backend is re-resolved (3s)
	CallTimeout   time.Duration // one resolve or dial (30s)
	BackoffMin    time.Duration // first retry delay (500ms)
	BackoffMax    time.Duration // longest retry delay (10s)
	ConnectWait   time.Duration // how long a local connection waits for a backend (10s)
	StreamTimeout time.Duration // how long opening a stream may take before the upstream counts as dead (10s)
}

// Manager owns every forward.
type Manager struct {
	emit func(Forward)
	opts Options

	mu       sync.Mutex
	forwards map[string]*running
	order    []string
	closed   bool
	wg       sync.WaitGroup

	listen func(port int) (net.Listener, error) // tests replace it
}

// NewManager returns a Manager that reports every state change to emit.
func NewManager(emit func(Forward), opts Options) *Manager {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&opts.CheckInterval, 3*time.Second)
	def(&opts.CallTimeout, 30*time.Second)
	def(&opts.BackoffMin, 500*time.Millisecond)
	def(&opts.BackoffMax, 10*time.Second)
	def(&opts.ConnectWait, 10*time.Second)
	def(&opts.StreamTimeout, 10*time.Second)
	return &Manager{emit: emit, opts: opts, forwards: map[string]*running{}, listen: listen}
}

type running struct {
	m      *Manager
	up     Upstream
	ctx    context.Context
	cancel context.CancelFunc
	ln     net.Listener
	// check asks for an immediate re-resolve, wake ends a retry delay early.
	check chan struct{}
	wake  chan struct{}

	// mu guards what follows and orders the forward's events: nothing is
	// emitted after Stopped.
	mu   sync.Mutex
	info Forward
	link *link // the upstream of new local connections, nil while there is none
	// retired holds the upstreams still carrying earlier local connections.
	retired map[*link]struct{}
	// changed is closed and replaced whenever link or the state changes.
	changed   chan struct{}
	requestID int
}

// link is one upstream connection and the local connections on it.
type link struct {
	conn httpstream.Connection
	// lost is closed when no more streams should be opened on conn.
	lost    chan struct{}
	users   int  // local connections on conn; guarded by running.mu
	retired bool // conn still works for them; guarded by running.mu

	// lastByte is when a stream last moved bytes; writing counts the streams
	// with bytes waiting on their local client.
	lastByte atomic.Int64
	writing  atomic.Int32
}

func (l *link) moved() { l.lastByte.Store(time.Now().UnixNano()) }

// flowing reports whether conn has shown life within window. All streams
// share it without flow control, so a slow client delays everything else,
// the reply to a new stream included.
func (l *link) flowing(window time.Duration) bool {
	return l.writing.Load() > 0 || time.Since(time.Unix(0, l.lastByte.Load())) < window
}

// Start listens on 127.0.0.1 and forwards to b, reconnecting through up.
// parent bounds the forward's life.
func (m *Manager) Start(parent context.Context, req Request, savedID string, up Upstream, b Backend) (Forward, error) {
	ln, err := m.listen(req.LocalPort)
	if err != nil {
		return Forward{}, err
	}
	id, err := newID()
	if err != nil {
		_ = ln.Close()
		return Forward{}, err
	}
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		return Forward{}, apierr.New(apierr.Internal, "listener has no TCP address")
	}
	ctx, cancel := context.WithCancel(parent)
	f := &running{
		m: m, up: up, ctx: ctx, cancel: cancel, ln: ln,
		check:   make(chan struct{}, 1),
		wake:    make(chan struct{}, 1),
		changed: make(chan struct{}),
		retired: map[*link]struct{}{},
		info: Forward{
			ID: id, Target: req.Target(), LocalPort: addr.Port, Address: addr.String(),
			Pod: b.Pod, PodPort: b.Port, State: Starting, SavedID: savedID,
		},
	}

	m.mu.Lock()
	// live counts the forwards holding a port; a failed one of this saved
	// forward is replaced.
	live, savedRunning := 0, false
	var replaced []*running
	for _, old := range m.forwards {
		i := old.snapshot()
		same := savedID != "" && i.SavedID == savedID
		if i.State != Failed {
			live++
			savedRunning = savedRunning || same
		} else if same {
			replaced = append(replaced, old)
		}
	}
	var refusal *apierr.Error
	switch {
	case m.closed:
		refusal = apierr.New(apierr.Internal, "shutting down")
	case live >= MaxForwards:
		refusal = apierr.New(apierr.Invalid, "%s", TooManyForwards)
	case savedRunning:
		refusal = apierr.New(apierr.Conflict, "this saved forward is already running")
	}
	if refusal != nil {
		m.mu.Unlock()
		cancel()
		_ = ln.Close()
		return Forward{}, refusal
	}
	for _, old := range replaced {
		m.removeLocked(old.snapshot().ID)
	}
	m.forwards[id] = f
	m.order = append(m.order, id)
	m.wg.Add(2)
	m.mu.Unlock()
	for _, old := range replaced {
		old.stop("restarted")
	}

	info := f.update(func(*Forward) {})
	go f.accept()
	go f.run(b)
	return info, nil
}

// listen binds port on 127.0.0.1 only. A port something already answers on
// is refused: macOS lets a 127.0.0.1 listener shadow another program's
// wildcard one.
func listen(port int) (net.Listener, error) {
	if port < 0 || port > 65535 {
		return nil, apierr.New(apierr.Invalid, "local port must be between 0 and 65535")
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if port != 0 {
		if c, err := net.DialTimeout("tcp4", addr, time.Second); err == nil {
			_ = c.Close()
			return nil, apierr.New(apierr.Conflict, "local port %d is already in use", port)
		}
	}
	ln, err := net.Listen("tcp4", addr)
	switch {
	case errors.Is(err, syscall.EADDRINUSE):
		return nil, apierr.New(apierr.Conflict, "local port %d is already in use", port)
	case errors.Is(err, syscall.EACCES):
		return nil, apierr.New(apierr.Invalid, "not allowed to listen on local port %d; use a port above 1023", port)
	case err != nil:
		return nil, apierr.New(apierr.Internal, "listen on %s: %v", addr, err)
	}
	return ln, nil
}

var randRead = rand.Read

func newID() (string, error) {
	b := make([]byte, 8)
	if _, err := randRead(b); err != nil {
		return "", apierr.New(apierr.Internal, "generate id: %v", err)
	}
	return hex.EncodeToString(b), nil
}

// List returns the forwards, oldest first.
func (m *Manager) List() []Forward {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Forward, 0, len(m.order))
	for _, id := range m.order {
		out = append(out, m.forwards[id].snapshot())
	}
	return out
}

// Stop ends forward id: its port is free when Stop returns.
func (m *Manager) Stop(id, reason string) (Forward, error) {
	m.mu.Lock()
	f := m.forwards[id]
	if f != nil {
		m.removeLocked(id)
	}
	m.mu.Unlock()
	if f == nil {
		return Forward{}, apierr.New(apierr.NotFound, "port-forward %s not found", id)
	}
	return f.stop(reason), nil
}

// StopCluster ends every forward of cluster and returns them. It does not
// wait for their goroutines, so it may be called from one.
func (m *Manager) StopCluster(cluster, reason string) []Forward {
	return m.stopWhere(func(f *running) bool { return f.snapshot().Cluster == cluster }, reason)
}

// StopOwned ends the forwards of cluster whose Upstream owns accepts, and
// returns them, as StopCluster does.
func (m *Manager) StopOwned(cluster string, owns func(Upstream) bool, reason string) []Forward {
	return m.stopWhere(func(f *running) bool { return f.snapshot().Cluster == cluster && owns(f.up) }, reason)
}

// Close ends every forward and refuses new ones. Their ports are free when it
// returns; goroutines still in a cluster call are left to Wait.
func (m *Manager) Close() []Forward {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	return m.stopWhere(func(*running) bool { return true }, "Spar is closing")
}

// Wait waits for the goroutines of a closed Manager.
func (m *Manager) Wait() { m.wg.Wait() }

func (m *Manager) stopWhere(match func(*running) bool, reason string) []Forward {
	m.mu.Lock()
	var stop []*running
	for _, id := range slices.Clone(m.order) {
		if f := m.forwards[id]; match(f) {
			m.removeLocked(id)
			stop = append(stop, f)
		}
	}
	m.mu.Unlock()
	out := make([]Forward, 0, len(stop))
	for _, f := range stop {
		out = append(out, f.stop(reason))
	}
	return out
}

func (m *Manager) removeLocked(id string) {
	delete(m.forwards, id)
	m.order = slices.DeleteFunc(m.order, func(x string) bool { return x == id })
}

func (f *running) snapshot() Forward {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.info
}

// update applies change and emits the result. Stopped is final, and Failed
// only gives way to Stopped.
func (f *running) update(change func(*Forward)) Forward {
	f.mu.Lock()
	defer f.mu.Unlock()
	next := f.info
	change(&next)
	if f.info.State == Stopped || f.info.State == Failed && next.State != Stopped {
		return f.info
	}
	f.info = next
	f.m.emit(next)
	return next
}

// signalLocked wakes the local connections waiting for a change.
func (f *running) signalLocked() {
	close(f.changed)
	f.changed = make(chan struct{})
}

// activate makes c, connected to b, the upstream and wakes waiting local
// connections. It is refused once the forward has ended.
func (f *running) activate(c httpstream.Connection, b Backend) (*link, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ctx.Err() != nil || f.info.State == Stopped || f.info.State == Failed {
		return nil, false
	}
	f.link = &link{conn: c, lost: make(chan struct{})}
	f.info.State, f.info.Reason, f.info.Pod, f.info.PodPort = Active, "", b.Pod, b.Port
	f.m.emit(f.info)
	f.signalLocked()
	return f.link, true
}

// drop forgets the current upstream and returns it for the caller to close.
func (f *running) drop() httpstream.Connection {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.link == nil {
		return nil
	}
	c := f.link.conn
	f.link = nil
	return c
}

// unusable handles l, which a local connection could not open its streams on,
// and has run connect anew. A connection still moving bytes is only busy: it
// is retired and closed once its local connections end. A silent one is dead
// and closed now; its close channel may never fire.
func (f *running) unusable(l *link) {
	f.mu.Lock()
	l.users--
	if f.link == l {
		f.link = nil
		l.retired = l.flowing(f.m.opts.StreamTimeout)
		close(l.lost)
	}
	closing := !l.retired || l.users == 0
	if closing {
		delete(f.retired, l)
	} else {
		f.retired[l] = struct{}{}
	}
	f.mu.Unlock()
	if closing {
		closeConn(l.conn)
	}
}

// release ends one local connection's use of l.
func (f *running) release(l *link) {
	f.mu.Lock()
	l.users--
	_, retired := f.retired[l]
	closing := retired && l.users == 0
	if closing {
		delete(f.retired, l)
	}
	f.mu.Unlock()
	if closing {
		closeConn(l.conn)
	}
}

// lostReason says why watch gave up l, whose lost channel is closed.
func (f *running) lostReason(l *link, pod string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if l.retired {
		return "the connection to pod " + pod + " is busy; opening another"
	}
	return "lost the connection to pod " + pod
}

// clearError removes the last connection error of an active forward.
func (f *running) clearError() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.info.State == Active && f.info.Reason != "" {
		f.info.Reason = ""
		f.m.emit(f.info)
	}
}

func closeConn(c httpstream.Connection) {
	if c != nil {
		_ = c.Close() // already broken is fine
	}
}

// halt releases the listener, the upstreams and every goroutine.
func (f *running) halt() {
	f.cancel()
	_ = f.ln.Close()
	closeConn(f.drop())
	f.mu.Lock()
	retired := slices.Collect(maps.Keys(f.retired))
	clear(f.retired)
	f.mu.Unlock()
	for _, l := range retired {
		closeConn(l.conn)
	}
}

func (f *running) stop(reason string) Forward {
	out := f.update(func(i *Forward) { i.State, i.Reason = Stopped, reason })
	f.halt()
	return out
}

// run keeps the upstream connected until the forward ends.
func (f *running) run(b Backend) {
	defer f.m.wg.Done()
	delay, resolved := time.Duration(0), true
	prefer := b
	for {
		if !f.sleep(delay) {
			return
		}
		var err error
		if !resolved {
			b, err = f.resolve(prefer)
		}
		resolved = false
		var conn httpstream.Connection
		if err == nil {
			conn, err = f.dial(b)
		}
		if f.ctx.Err() != nil {
			closeConn(conn)
			return
		}
		if err != nil {
			ae := apierr.As(err)
			// Permission will not come back by retrying.
			if ae.Code == apierr.Forbidden || errors.Is(err, ErrGiveUp) {
				f.fail(ae.Message)
				return
			}
			f.update(func(i *Forward) { i.State, i.Reason = Reconnecting, ae.Message })
			delay = f.backoff(delay)
			continue
		}
		prefer = b
		l, ok := f.activate(conn, b)
		if !ok { // stopped while dialling
			closeConn(conn)
			return
		}
		since := time.Now()
		reason, refused := f.watch(l, b)
		if refused {
			f.fail(reason)
			return
		}
		closeConn(f.drop())
		if f.ctx.Err() != nil {
			return
		}
		f.update(func(i *Forward) { i.State, i.Reason = Reconnecting, reason })
		// A connection that held is replaced at once; one that keeps
		// dropping backs off.
		if time.Since(since) > f.m.opts.BackoffMax {
			delay = 0
		} else {
			delay = f.backoff(delay)
		}
	}
}

func (f *running) backoff(d time.Duration) time.Duration {
	return min(max(2*d, f.m.opts.BackoffMin), f.m.opts.BackoffMax)
}

// sleep waits d before the next attempt. A local connection waiting for a
// backend cuts it short, but not below BackoffMin.
func (f *running) sleep(d time.Duration) bool {
	if d <= 0 {
		return f.ctx.Err() == nil
	}
	start := time.Now()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-f.ctx.Done():
	case <-f.wake:
		early := time.NewTimer(min(d, f.m.opts.BackoffMin) - time.Since(start))
		defer early.Stop()
		select {
		case <-early.C:
		case <-f.ctx.Done():
		}
	}
	return f.ctx.Err() == nil
}

// fail ends the forward for good, keeping it listed with why.
func (f *running) fail(reason string) {
	f.update(func(i *Forward) { i.State, i.Reason = Failed, reason })
	f.halt()
}

// watch blocks until conn to b is no longer the one to use and says why.
// refused means the forward may no longer look at its backend and has to end.
func (f *running) watch(l *link, b Backend) (reason string, refused bool) {
	t := time.NewTicker(f.m.opts.CheckInterval)
	defer t.Stop()
	for {
		select {
		case <-f.ctx.Done():
			return "", false
		case <-l.conn.CloseChan():
			return "lost the connection to pod " + b.Pod, false
		case <-l.lost:
			return f.lostReason(l, b.Pod), false
		case <-t.C:
		case <-f.check:
		}
		next, err := f.resolve(b)
		if err != nil {
			// Only a definite answer drops a working connection; an API
			// server that cannot be asked does not.
			switch ae := apierr.As(err); ae.Code {
			case apierr.Forbidden:
				return ae.Message, true
			case apierr.NotFound, apierr.Invalid:
				return ae.Message, false
			}
			continue
		}
		if next != b {
			return fmt.Sprintf("pod %s was replaced", b.Pod), false
		}
	}
}

func (f *running) resolve(prefer Backend) (Backend, error) {
	ctx, cancel := context.WithTimeout(f.ctx, f.m.opts.CallTimeout)
	defer cancel()
	return f.up.Resolve(ctx, prefer)
}

func (f *running) dial(b Backend) (httpstream.Connection, error) {
	ctx, cancel := context.WithTimeout(f.ctx, f.m.opts.CallTimeout)
	defer cancel()
	return f.up.Dial(ctx, b)
}

func (f *running) accept() {
	defer f.m.wg.Done()
	for {
		c, err := f.ln.Accept()
		if err != nil {
			if f.ctx.Err() != nil {
				return
			}
			// Running out of descriptors, or a client that gave up, passes.
			if temporary(err) {
				select {
				case <-time.After(acceptRetry):
				case <-f.ctx.Done():
				}
				continue
			}
			f.update(func(i *Forward) { i.State, i.Reason = Failed, "stopped listening: "+err.Error() })
			f.halt()
			return
		}
		f.m.wg.Add(1) // accept is counted, so the group is not at zero
		go f.serve(c)
	}
}

const acceptRetry = 100 * time.Millisecond

func temporary(err error) bool {
	return errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE) || errors.Is(err, syscall.ECONNABORTED)
}

// upstream waits for the connection to the backend, while there is none for
// at most ConnectWait, and takes a use of it.
func (f *running) upstream() (l *link, port, requestID int) {
	timeout := time.NewTimer(f.m.opts.ConnectWait)
	defer timeout.Stop()
	for {
		f.mu.Lock()
		l, changed := f.link, f.changed
		if l != nil {
			l.users++
			f.requestID++
			port, requestID = f.info.PodPort, f.requestID
			f.mu.Unlock()
			return l, port, requestID
		}
		f.mu.Unlock()
		select {
		case f.wake <- struct{}{}: // someone is waiting: retry now
		default:
		}
		select {
		case <-changed:
		case <-timeout.C:
			return nil, 0, 0
		case <-f.ctx.Done():
			return nil, 0, 0
		}
	}
}

// connFailed records a failed local connection and has the backend checked.
func (f *running) connFailed(msg string) {
	const maxReason = 300
	if len(msg) > maxReason {
		msg = strings.ToValidUTF8(msg[:maxReason], "") + "..."
	}
	f.update(func(i *Forward) {
		if i.State == Active {
			i.Reason = msg
		}
	})
	select {
	case f.check <- struct{}{}:
	default:
	}
}

// createStream is conn.CreateStream bounded by StreamTimeout: on a dead
// connection the reply never comes.
func (f *running) createStream(conn httpstream.Connection, headers http.Header) (httpstream.Stream, error) {
	type result struct {
		stream httpstream.Stream
		err    error
	}
	done := make(chan result)
	gaveUp := make(chan struct{})
	defer close(gaveUp)
	h := headers.Clone()
	go func() {
		s, err := conn.CreateStream(h)
		select {
		case done <- result{s, err}:
		case <-gaveUp:
			// Nobody will use it, and conn may live on for other streams.
			if err == nil {
				discardStream(conn, s)
			}
		}
	}()
	t := time.NewTimer(f.m.opts.StreamTimeout)
	defer t.Stop()
	select {
	case r := <-done:
		return r.stream, r.err
	case <-t.C:
		return nil, apierr.New(apierr.Unreachable, "no reply to a new stream")
	case <-f.ctx.Done():
		return nil, f.ctx.Err()
	}
}

// discardStream resets a stream that will not be used. It writes to the
// socket, so it can block until conn is closed.
func discardStream(conn httpstream.Connection, s httpstream.Stream) {
	conn.RemoveStreams(s)
	_ = s.Reset() // already broken is fine
}

// streams opens the error and data streams of one local connection.
func (f *running) streams(conn httpstream.Connection, port, id int) (errorStream, data httpstream.Stream, err error) {
	headers := http.Header{}
	headers.Set(corev1.StreamType, corev1.StreamTypeError)
	headers.Set(corev1.PortHeader, strconv.Itoa(port))
	headers.Set(corev1.PortForwardRequestIDHeader, strconv.Itoa(id))
	if errorStream, err = f.createStream(conn, headers); err != nil {
		return nil, nil, err
	}
	_ = errorStream.Close() // nothing is written to it
	headers.Set(corev1.StreamType, corev1.StreamTypeData)
	if data, err = f.createStream(conn, headers); err != nil {
		go discardStream(conn, errorStream) // the caller must not wait on a stalled socket
		return nil, nil, err
	}
	return errorStream, data, nil
}

// serve copies one local connection to a pair of streams, as kubectl does.
// Without a backend the connection is closed.
func (f *running) serve(local net.Conn) {
	defer f.m.wg.Done()
	defer func() { _ = local.Close() }()
	stop := context.AfterFunc(f.ctx, func() { _ = local.Close() })
	defer stop()

	var (
		l                 *link
		errorStream, data httpstream.Stream
	)
	// Nothing has been read from the client yet, so a connection that cannot
	// take its streams is replaced and it is tried once more.
	for attempt := 0; ; attempt++ {
		c, port, id := f.upstream()
		if c == nil {
			return
		}
		var err error
		if errorStream, data, err = f.streams(c.conn, port, id); err == nil {
			l = c
			break
		}
		if f.ctx.Err() != nil {
			return
		}
		f.unusable(c)
		if attempt > 0 {
			return
		}
	}
	defer f.release(l)
	defer l.conn.RemoveStreams(errorStream, data)
	remoteError := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(errorStream) // a reset stream has nothing to report
		remoteError <- string(b)
	}()

	remoteDone := make(chan struct{})
	localFailed := make(chan struct{})
	go func() {
		defer close(remoteDone)
		f.receive(l, local, data)
	}()
	go func() {
		defer func() { _ = data.Close() }() // no more data from this side
		sent := writerFunc(func(p []byte) (int, error) {
			n, err := data.Write(p)
			l.moved()
			return n, err
		})
		if _, err := io.Copy(sent, local); err != nil && !errors.Is(err, net.ErrClosed) {
			close(localFailed)
		}
	}()
	select {
	case <-remoteDone:
	case <-localFailed:
	case <-f.ctx.Done():
	}
	_ = data.Reset() // discard unsent data so the error stream can finish
	select {
	case msg := <-remoteError:
		if msg != "" {
			f.connFailed(msg)
		}
	case <-f.ctx.Done():
	}
}

type writerFunc func([]byte) (int, error)

func (w writerFunc) Write(p []byte) (int, error) { return w(p) }

// receive copies from the pod to the client until either side ends.
func (f *running) receive(l *link, local io.Writer, data io.Reader) {
	buf := make([]byte, 32<<10)
	for first := true; ; {
		n, err := data.Read(buf)
		if n > 0 {
			l.moved()
			// The first bytes show the port is being served.
			if first {
				first = false
				f.clearError()
			}
			l.writing.Add(1)
			_, werr := local.Write(buf[:n])
			l.writing.Add(-1)
			l.moved()
			if werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}
