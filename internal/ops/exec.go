package ops

import (
	"context"
	"io"
	"net/url"
	"strings"
	"sync/atomic"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/streaming/pkg/httpstream"

	"github.com/SeptBlast/spar/internal/apierr"
)

const (
	defaultShell  = "/bin/bash"
	fallbackShell = "/bin/sh"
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

// executorFactory builds the executor for an exec request URL.
type executorFactory func(*rest.Config, string, *url.URL) (remotecommand.Executor, error)

// ExecOptions tunes Exec. The zero value selects the production executor.
type ExecOptions struct {
	// Factory overrides executor construction (tests inject it). The method
	// argument is "POST"; the default factory ignores it and builds a
	// websocket executor with SPDY fallback.
	Factory executorFactory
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
// session's input and resize handlers and sending stdout chunks to out.
func Exec(ctx context.Context, cfg *rest.Config, kube kubernetes.Interface, req ExecRequest, s *Session, out func([]byte)) error {
	return ExecWith(ctx, cfg, kube, req, s, out, ExecOptions{})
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

	stdinR, stdinW := io.Pipe()
	defer func() { _ = stdinR.Close() }()
	defer func() { _ = stdinW.Close() }()

	sizes := &sizeQueue{ctx: ctx, ch: make(chan remotecommand.TerminalSize, 1)}
	s.SetInput(func(b []byte) error {
		_, err := stdinW.Write(b)
		return err
	})
	s.SetResize(func(cols, rows uint16) error {
		sizes.push(remotecommand.TerminalSize{Width: cols, Height: rows})
		return nil
	})

	stdout := &chunkWriter{out: out}
	command := req.Command
	canFallback := len(command) == 0
	if canFallback {
		command = []string{defaultShell}
	}

	err := execOnce(ctx, cfg, kube, req, command, factory, stdinR, stdout, sizes)
	if err != nil && ctx.Err() == nil && canFallback && stdout.n.Load() == 0 && shellMissing(err) {
		err = execOnce(ctx, cfg, kube, req, []string{fallbackShell}, factory, stdinR, stdout, sizes)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return apierr.FromK8s(err)
	}
	return nil
}

func execOnce(ctx context.Context, cfg *rest.Config, kube kubernetes.Interface, req ExecRequest, command []string,
	factory executorFactory, stdin io.Reader, stdout io.Writer, sizes remotecommand.TerminalSizeQueue) error {
	u := kube.CoreV1().RESTClient().Post().
		Resource("pods").Namespace(req.Namespace).Name(req.Pod).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: req.Container,
			Command:   command,
			Stdin:     true,
			Stdout:    true,
			Stderr:    false,
			TTY:       true,
		}, scheme.ParameterCodec).URL()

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

// chunkWriter forwards each write to out as a fresh copy.
type chunkWriter struct {
	out func([]byte)
	n   atomic.Int64
}

func (w *chunkWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	w.n.Add(int64(len(p)))
	w.out(append([]byte(nil), p...))
	return len(p), nil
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
