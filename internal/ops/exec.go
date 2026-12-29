package ops

import (
	"context"
	"errors"
	"io"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	utilexec "k8s.io/client-go/util/exec"
	"k8s.io/streaming/pkg/httpstream"

	"github.com/SeptBlast/spar/internal/apierr"
)

const (
	defaultShell  = "/bin/bash"
	fallbackShell = "/bin/sh"

	// Shell output is coalesced into one chunk per execFlushPeriod, or
	// sooner when execMaxChunk bytes are buffered.
	execFlushPeriod = 16 * time.Millisecond
	execMaxChunk    = 64 << 10
)

// ExecRequest selects the pod container to open a shell in. An empty
// Command means /bin/bash, falling back to /bin/sh if bash is missing.
type ExecRequest struct {
	Cluster   string   `json:"cluster"`
	Namespace string   `json:"namespace"`
	Pod       string   `json:"pod"`
	Container string   `json:"container"`
	Command   []string `json:"command"`
}

// DebugRequest adds a debug (ephemeral) container to a pod and opens a
// terminal in it. Target, when set, is the container whose process namespace
// it shares. An empty Image is the configured debug image; an empty Command
// runs the image's own.
type DebugRequest struct {
	Cluster   string   `json:"cluster"`
	Namespace string   `json:"namespace"`
	Pod       string   `json:"pod"`
	Target    string   `json:"target"`
	Image     string   `json:"image"`
	Command   []string `json:"command"`
}

// executorFactory builds the executor for an exec request URL.
type executorFactory func(*rest.Config, string, *url.URL) (remotecommand.Executor, error)

// ExecOptions tunes Exec. The zero value selects the production executor.
type ExecOptions struct {
	// Factory overrides executor construction (tests inject it). The method
	// argument is "POST"; the default factory ignores it and builds a
	// websocket executor with SPDY fallback.
	Factory executorFactory

	// flushPeriod overrides execFlushPeriod (tests inject it).
	flushPeriod time.Duration
	// attach connects to the container's own process instead of running a
	// command in it.
	attach bool
}

func defaultExecutorFactory(cfg *rest.Config, _ string, u *url.URL) (remotecommand.Executor, error) {
	ws, err := remotecommand.NewWebSocketExecutor(cfg, "GET", u.String())
	if err != nil {
		return nil, err
	}
	spdy, err := remotecommand.NewSPDYExecutor(cfg, "POST", u)
	if err != nil {
		return nil, err
	}
	return remotecommand.NewFallbackExecutor(ws, spdy, func(err error) bool {
		return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
	})
}

// Exec runs an interactive TTY shell in the pod container, wiring the
// session's input and resize handlers and sending coalesced stdout chunks of
// at most execMaxChunk bytes to out, all of them before returning. A slow out
// blocks the shell's output stream rather than growing a buffer.
func Exec(ctx context.Context, cfg *rest.Config, kube kubernetes.Interface, req ExecRequest, s *Session, out func([]byte)) error {
	return ExecWith(ctx, cfg, kube, req, s, out, ExecOptions{})
}

// Attach is Exec for the main process of a container started with a TTY and
// stdin (a debug container or node shell). req.Command is ignored.
func Attach(ctx context.Context, cfg *rest.Config, kube kubernetes.Interface, req ExecRequest, s *Session, out func([]byte)) error {
	return ExecWith(ctx, cfg, kube, req, s, out, ExecOptions{attach: true})
}

// ExecWith is Exec with explicit options.
func ExecWith(ctx context.Context, cfg *rest.Config, kube kubernetes.Interface, req ExecRequest, s *Session, out func([]byte), opts ExecOptions) error {
	if req.Namespace == "" || req.Pod == "" {
		return apierr.New(apierr.Invalid, "namespace and pod are required")
	}
	factory := opts.Factory
	if factory == nil {
		factory = defaultExecutorFactory
	}

	// A child context lets every attempt's resize goroutine end when
	// ExecWith returns, independent of the caller's cancellation.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var lastSize atomic.Uint32 // cols<<16 | rows; 0 means none yet
	// early is the input sent before the shell printed anything. If bash
	// turns out missing, it is replayed into the /bin/sh fallback.
	var earlyMu sync.Mutex
	var early []byte
	var earlyFull bool
	period := opts.flushPeriod
	if period <= 0 {
		period = execFlushPeriod
	}
	stdout := &chunkWriter{out: out, period: period}
	defer stdout.close() // flush the tail before the caller reports the exit
	command := req.Command
	canFallback := len(command) == 0 && !opts.attach
	if canFallback {
		command = []string{defaultShell}
	}

	run := func(cmd []string) error {
		// Each attempt owns its stdin pipe and size queue so goroutines
		// left behind by a failed attempt cannot steal input or resizes.
		actx, acancel := context.WithCancel(ctx)
		stdinR, stdinW := io.Pipe()
		defer func() {
			acancel()
			_ = stdinR.Close()
			_ = stdinW.Close()
		}()
		sizes := &sizeQueue{ctx: actx, ch: make(chan remotecommand.TerminalSize, 1)}
		if v := lastSize.Load(); v != 0 {
			sizes.push(remotecommand.TerminalSize{Width: uint16(v >> 16), Height: uint16(v)})
		}
		// Input goes through a queue drained by one writer per attempt, so
		// SessionInput never blocks on the pipe (it blocks until the stream
		// reads) and order holds: the backlog first, then live input.
		queue := make(chan []byte, 1024)
		go func() {
			for {
				select {
				case b := <-queue:
					if _, err := stdinW.Write(b); err != nil {
						return
					}
				case <-actx.Done():
					return
				}
			}
		}()
		keep := func(b []byte) {
			earlyMu.Lock()
			if stdout.n.Load() == 0 && !earlyFull {
				if len(early)+len(b) <= maxPendingInput {
					early = append(early, b...)
				} else {
					earlyFull = true // stop: a later, smaller chunk would leave a gap in the replay
				}
			}
			earlyMu.Unlock()
		}
		var qmu sync.Mutex // installs the handler and queues the backlog atomically
		enqueue := func(b []byte) error {
			select {
			case queue <- b:
				return nil
			default:
				return apierr.New(apierr.Invalid, "shell input is not being read")
			}
		}
		earlyMu.Lock()
		backlog := append([]byte(nil), early...)
		earlyMu.Unlock()
		qmu.Lock()
		pending := s.TakeInput(func(b []byte) error {
			qmu.Lock()
			defer qmu.Unlock()
			keep(b)
			return enqueue(append([]byte(nil), b...))
		})
		keep(pending)
		if backlog = append(backlog, pending...); len(backlog) > 0 {
			_ = enqueue(backlog)
		}
		qmu.Unlock()
		s.SetResize(func(cols, rows uint16) error {
			lastSize.Store(uint32(cols)<<16 | uint32(rows))
			sizes.push(remotecommand.TerminalSize{Width: cols, Height: rows})
			return nil
		})
		u := streamURL(kube, req, cmd, opts.attach)
		return execOnce(actx, cfg, u, factory, stdinR, stdout, sizes)
	}

	err := run(command)
	if err != nil && ctx.Err() == nil && canFallback && stdout.n.Load() == 0 &&
		!apierrors.IsNotFound(err) && shellMissing(err) {
		err = run([]string{fallbackShell})
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		var ce utilexec.CodeExitError
		if errors.As(err, &ce) {
			return nil // the shell ran and exited non-zero: a normal end
		}
		return apierr.FromK8s(err)
	}
	return nil
}

// streamURL is the exec, or attach, subresource URL of req's container.
func streamURL(kube kubernetes.Interface, req ExecRequest, command []string, attach bool) *url.URL {
	r := kube.CoreV1().RESTClient().Post().Resource("pods").Namespace(req.Namespace).Name(req.Pod)
	if attach {
		return r.SubResource("attach").VersionedParams(&corev1.PodAttachOptions{
			Container: req.Container, Stdin: true, Stdout: true, TTY: true,
		}, scheme.ParameterCodec).URL()
	}
	return r.SubResource("exec").VersionedParams(&corev1.PodExecOptions{
		Container: req.Container,
		Command:   command,
		Stdin:     true,
		Stdout:    true,
		Stderr:    false,
		TTY:       true,
	}, scheme.ParameterCodec).URL()
}

func execOnce(ctx context.Context, cfg *rest.Config, u *url.URL, factory executorFactory,
	stdin io.Reader, stdout io.Writer, sizes remotecommand.TerminalSizeQueue) error {
	exec, err := factory(cfg, "POST", u)
	if err != nil {
		return err
	}
	return exec.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdin:             stdin,
		Stdout:            stdout,
		Tty:               true,
		TerminalSizeQueue: sizes,
	})
}

func shellMissing(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not found") || strings.Contains(msg, "no such file")
}

// chunkWriter coalesces writes into chunks of at most execMaxChunk bytes and
// hands each to out, which owns it. A chunk is sent when full, period after
// its first byte, or on close. A UTF-8 sequence cut off at the end of the
// buffer waits for the next write (close sends it as is), because each chunk
// is encoded as text on its own. out runs under mu: that keeps byte order and
// makes writers wait while out is busy.
type chunkWriter struct {
	out    func([]byte)
	period time.Duration
	n      atomic.Int64 // bytes accepted

	mu     sync.Mutex
	buf    []byte
	timer  *time.Timer // pending flush of buf, if any
	closed bool
}

func (w *chunkWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	w.n.Add(int64(len(p)))
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, io.ErrClosedPipe
	}
	total := len(p)
	for len(p) > 0 {
		k := min(len(p), execMaxChunk-len(w.buf))
		w.buf = append(w.buf, p[:k]...)
		p = p[k:]
		if len(w.buf) == execMaxChunk {
			w.flushLocked(false)
		}
	}
	if len(w.buf) > 0 && w.timer == nil {
		w.timer = time.AfterFunc(w.period, w.flush)
	}
	return total, nil
}

func (w *chunkWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.flushLocked(false)
}

// close sends what is buffered; later writes fail and reach nobody.
func (w *chunkWriter) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.flushLocked(true)
	w.closed = true
}

// flushLocked sends the buffer; unless final, an incomplete trailing UTF-8
// sequence stays in it.
func (w *chunkWriter) flushLocked(final bool) {
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	n := len(w.buf)
	if !final {
		n -= incompleteTail(w.buf)
	}
	if n == 0 {
		return
	}
	b := w.buf[:n:n]
	w.buf = append([]byte(nil), w.buf[n:]...) // nil when nothing is held
	w.out(b)
}

// incompleteTail is the length of a UTF-8 sequence cut off at the end of b,
// at most utf8.UTFMax-1. Bytes that can never become valid count as 0.
func incompleteTail(b []byte) int {
	for i := 1; i < utf8.UTFMax && i <= len(b); i++ {
		if tail := b[len(b)-i:]; utf8.RuneStart(tail[0]) {
			if utf8.FullRune(tail) {
				return 0
			}
			return i
		}
	}
	return 0
}

// sizeQueue holds at most one pending size; newer sizes replace stale ones.
type sizeQueue struct {
	ctx context.Context
	ch  chan remotecommand.TerminalSize
}

func (q *sizeQueue) push(sz remotecommand.TerminalSize) {
	for {
		select {
		case q.ch <- sz:
			return
		default:
		}
		select {
		case <-q.ch:
		default:
		}
	}
}

// Next implements remotecommand.TerminalSizeQueue; nil means stop.
func (q *sizeQueue) Next() *remotecommand.TerminalSize {
	select {
	case sz := <-q.ch:
		return &sz
	case <-q.ctx.Done():
		return nil
	}
}
