package ops

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	utilexec "k8s.io/client-go/util/exec"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/event"
)

type fakeExec struct {
	run func(ctx context.Context, u *url.URL, o remotecommand.StreamOptions) error
	u   *url.URL
}

func (f *fakeExec) Stream(o remotecommand.StreamOptions) error {
	return f.StreamWithContext(context.Background(), o)
}

func (f *fakeExec) StreamWithContext(ctx context.Context, o remotecommand.StreamOptions) error {
	return f.run(ctx, f.u, o)
}

func fakeFactory(run func(ctx context.Context, u *url.URL, o remotecommand.StreamOptions) error) ExecOptions {
	return ExecOptions{Factory: func(_ *rest.Config, _ string, u *url.URL) (remotecommand.Executor, error) {
		return &fakeExec{run: run, u: u}, nil
	}}
}

func testKube(t *testing.T) kubernetes.Interface {
	t.Helper()
	k, err := kubernetes.NewForConfig(&rest.Config{Host: "https://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	return k
}

type outSink struct {
	mu   sync.Mutex
	data []byte
}

func (o *outSink) write(b []byte) {
	o.mu.Lock()
	o.data = append(o.data, b...)
	o.mu.Unlock()
}

func (o *outSink) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return string(o.data)
}

func TestExecWiresStdinAndStdout(t *testing.T) {
	s := &Session{}
	out := &outSink{}
	var cmd []string
	opts := fakeFactory(func(ctx context.Context, u *url.URL, o remotecommand.StreamOptions) error {
		cmd = u.Query()["command"]
		if u.Query().Get("tty") != "true" || u.Query().Get("stdin") != "true" {
			t.Errorf("bad query: %v", u.Query())
		}
		buf := make([]byte, 3)
		if _, err := io.ReadFull(o.Stdin, buf); err != nil {
			return err
		}
		_, err := o.Stdout.Write(append([]byte("got:"), buf...))
		return err
	})
	done := make(chan error, 1)
	go func() {
		done <- ExecWith(context.Background(), &rest.Config{}, testKube(t), ExecRequest{Namespace: "ns", Pod: "p"}, s, out.write, opts)
	}()
	waitFor(t, func() bool { return s.inputFn() != nil })
	if err := s.inputFn()([]byte("ls\n")); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if out.String() != "got:ls\n" {
		t.Fatalf("out=%q", out.String())
	}
	if len(cmd) != 1 || cmd[0] != "/bin/bash" {
		t.Fatalf("cmd=%v", cmd)
	}
}

func waitFor(t *testing.T, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !f() {
		if time.Now().After(deadline) {
			t.Fatal("timeout")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestExecCoalescesOutput(t *testing.T) {
	big := bytes.Repeat([]byte("0123456789abcdef"), 3*execMaxChunk/16+100)
	for _, tc := range []struct {
		name   string
		writes [][]byte
		chunks int
		err    error
	}{
		{"small writes become one chunk at stream end", bytes.SplitAfter([]byte(strings.Repeat("line\n", 500)), []byte("\n")), 1, nil},
		{"one huge write is split", [][]byte{big}, 4, nil},
		{"full buffer flushes early, order kept", [][]byte{[]byte("head"), big, []byte("tail")}, 4, nil},
		{"flushed on stream error", [][]byte{[]byte("a"), []byte("b")}, 1, errors.New("connection reset")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var chunks [][]byte
			opts := fakeFactory(func(_ context.Context, _ *url.URL, o remotecommand.StreamOptions) error {
				for _, w := range tc.writes {
					if _, err := o.Stdout.Write(w); err != nil {
						return err
					}
				}
				return tc.err
			})
			opts.flushPeriod = time.Hour
			err := ExecWith(context.Background(), &rest.Config{}, testKube(t), ExecRequest{Namespace: "ns", Pod: "p"}, &Session{},
				func(b []byte) { chunks = append(chunks, b) }, opts)
			if (err == nil) != (tc.err == nil) {
				t.Fatalf("err=%v", err)
			}
			if len(chunks) != tc.chunks {
				t.Fatalf("got %d chunks, want %d", len(chunks), tc.chunks)
			}
			for _, c := range chunks {
				if len(c) > execMaxChunk {
					t.Fatalf("chunk of %d bytes", len(c))
				}
			}
			if !bytes.Equal(bytes.Join(chunks, nil), bytes.Join(tc.writes, nil)) {
				t.Fatal("bytes lost or reordered")
			}
		})
	}
}

func TestExecFlushesOnTimerWhileStreaming(t *testing.T) {
	out := &outSink{}
	release := make(chan struct{})
	opts := fakeFactory(func(_ context.Context, _ *url.URL, o remotecommand.StreamOptions) error {
		if _, err := o.Stdout.Write([]byte("prompt$ ")); err != nil {
			return err
		}
		<-release
		return nil
	})
	done := make(chan error, 1)
	go func() {
		done <- ExecWith(context.Background(), &rest.Config{}, testKube(t), ExecRequest{Namespace: "ns", Pod: "p"}, &Session{}, out.write, opts)
	}()
	waitFor(t, func() bool { return out.String() == "prompt$ " })
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestExecSlowConsumerBlocksWriter(t *testing.T) {
	entered := make(chan struct{})
	unblock := make(chan struct{})
	written := make(chan struct{})
	opts := fakeFactory(func(_ context.Context, _ *url.URL, o remotecommand.StreamOptions) error {
		_, err := o.Stdout.Write(make([]byte, execMaxChunk))
		close(written)
		return err
	})
	opts.flushPeriod = time.Hour
	done := make(chan error, 1)
	go func() {
		done <- ExecWith(context.Background(), &rest.Config{}, testKube(t), ExecRequest{Namespace: "ns", Pod: "p"}, &Session{},
			func([]byte) { close(entered); <-unblock }, opts)
	}()
	<-entered
	select {
	case <-written:
		t.Fatal("write returned while the consumer was still busy")
	default:
	}
	close(unblock)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestExecResizeDeliversLatestSize(t *testing.T) {
	s := &Session{}
	got := make(chan remotecommand.TerminalSize, 1)
	started := make(chan struct{})
	release := make(chan struct{})
	opts := fakeFactory(func(ctx context.Context, _ *url.URL, o remotecommand.StreamOptions) error {
		close(started)
		<-release
		got <- *o.TerminalSizeQueue.Next()
		return nil
	})
	done := make(chan error, 1)
	go func() {
		done <- ExecWith(context.Background(), &rest.Config{}, testKube(t), ExecRequest{Namespace: "ns", Pod: "p"}, s, func([]byte) {}, opts)
	}()
	<-started
	waitFor(t, func() bool { return s.resizeFn() != nil })
	for _, sz := range [][2]uint16{{80, 24}, {100, 30}, {120, 40}} {
		if err := s.resizeFn()(sz[0], sz[1]); err != nil {
			t.Fatal(err)
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if sz := <-got; sz.Width != 120 || sz.Height != 40 {
		t.Fatalf("size=%+v", sz)
	}
}

func TestExecFallsBackToSh(t *testing.T) {
	var mu sync.Mutex
	var cmds []string
	out := &outSink{}
	opts := fakeFactory(func(ctx context.Context, u *url.URL, o remotecommand.StreamOptions) error {
		c := u.Query()["command"][0]
		mu.Lock()
		cmds = append(cmds, c)
		mu.Unlock()
		if c == "/bin/bash" {
			return errors.New(`exec: "/bin/bash": No such file or directory`)
		}
		_, err := o.Stdout.Write([]byte("sh ok"))
		return err
	})
	err := ExecWith(context.Background(), &rest.Config{}, testKube(t), ExecRequest{Namespace: "ns", Pod: "p"}, &Session{}, out.write, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(cmds) != 2 || cmds[1] != "/bin/sh" || out.String() != "sh ok" {
		t.Fatalf("cmds=%v out=%q", cmds, out.String())
	}
}

func TestExecExplicitCommandNotRetried(t *testing.T) {
	calls := 0
	opts := fakeFactory(func(context.Context, *url.URL, remotecommand.StreamOptions) error {
		calls++
		return errors.New("executable file not found in $PATH")
	})
	err := ExecWith(context.Background(), &rest.Config{}, testKube(t), ExecRequest{Namespace: "ns", Pod: "p", Command: []string{"foo"}}, &Session{}, func([]byte) {}, opts)
	if err == nil || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
	if ae := apierr.As(err); ae == nil {
		t.Fatal("want apierr")
	}
}

func TestExecNoFallbackAfterOutput(t *testing.T) {
	calls := 0
	opts := fakeFactory(func(_ context.Context, _ *url.URL, o remotecommand.StreamOptions) error {
		calls++
		_, _ = o.Stdout.Write([]byte("hi"))
		return errors.New("not found")
	})
	err := ExecWith(context.Background(), &rest.Config{}, testKube(t), ExecRequest{Namespace: "ns", Pod: "p"}, &Session{}, func([]byte) {}, opts)
	if err == nil || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestExecCancelReturnsCtxErr(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	opts := fakeFactory(func(ctx context.Context, _ *url.URL, _ remotecommand.StreamOptions) error {
		<-ctx.Done()
		return errors.New("stream closed")
	})
	done := make(chan error, 1)
	go func() {
		done <- ExecWith(ctx, &rest.Config{}, testKube(t), ExecRequest{Namespace: "ns", Pod: "p"}, &Session{}, func([]byte) {}, opts)
	}()
	time.Sleep(10 * time.Millisecond)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
}

func TestExecRequiresPod(t *testing.T) {
	err := ExecWith(context.Background(), &rest.Config{}, testKube(t), ExecRequest{}, &Session{}, func([]byte) {}, fakeFactory(nil))
	if ae := apierr.As(err); ae == nil || ae.Code != apierr.Invalid {
		t.Fatalf("err=%v", err)
	}
}

func TestExecFallbackIsolatesAttempts(t *testing.T) {
	s := &Session{}
	var attempt int
	var mu sync.Mutex
	dead := make(chan string, 8)
	res := make(chan string, 1)
	opts := fakeFactory(func(ctx context.Context, _ *url.URL, o remotecommand.StreamOptions) error {
		mu.Lock()
		attempt++
		n := attempt
		mu.Unlock()
		if n == 1 {
			// Mimic client-go: goroutines that outlive the failed stream.
			go func() {
				b := make([]byte, 16)
				if k, err := o.Stdin.Read(b); err == nil {
					dead <- "stdin:" + string(b[:k])
				}
			}()
			go func() {
				for sz := o.TerminalSizeQueue.Next(); sz != nil; sz = o.TerminalSizeQueue.Next() {
					_ = sz // attempt 1's own queue; consuming it is fine
				}
			}()
			if err := s.resizeFn()(50, 20); err != nil {
				return err
			}
			time.Sleep(20 * time.Millisecond) // let the dead goroutine drain
			return errors.New(`exec: "/bin/bash": no such file or directory`)
		}
		first := o.TerminalSizeQueue.Next()
		if first == nil || first.Width != 50 || first.Height != 20 {
			res <- "bad remembered size"
			return nil
		}
		in := s.inputFn()
		resz := s.resizeFn()
		go func() { _ = in([]byte("x")) }()
		buf := make([]byte, 1)
		if _, err := io.ReadFull(o.Stdin, buf); err != nil {
			return err
		}
		_ = resz(90, 30)
		sz := o.TerminalSizeQueue.Next()
		if string(buf) != "x" || sz == nil || sz.Width != 90 || sz.Height != 30 {
			res <- "bad input/resize"
			return nil
		}
		res <- "ok"
		return nil
	})
	done := make(chan error, 1)
	go func() {
		done <- ExecWith(context.Background(), &rest.Config{}, testKube(t), ExecRequest{Namespace: "ns", Pod: "p"}, s, func([]byte) {}, opts)
	}()
	// The second attempt's writer must not block on the dead stdin copier.
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if r := <-res; r != "ok" {
		t.Fatal(r)
	}
	select {
	case d := <-dead:
		t.Fatalf("dead attempt stole %s", d)
	default:
	}
}

func TestExecNonZeroExitIsNormalEnd(t *testing.T) {
	opts := fakeFactory(func(context.Context, *url.URL, remotecommand.StreamOptions) error {
		return utilexec.CodeExitError{Err: errors.New("command terminated with exit code 130"), Code: 130}
	})
	err := ExecWith(context.Background(), &rest.Config{}, testKube(t), ExecRequest{Namespace: "ns", Pod: "p"}, &Session{}, func([]byte) {}, opts)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
}

func TestExecNotFoundNotRetried(t *testing.T) {
	calls := 0
	opts := fakeFactory(func(context.Context, *url.URL, remotecommand.StreamOptions) error {
		calls++
		return apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, "p")
	})
	err := ExecWith(context.Background(), &rest.Config{}, testKube(t), ExecRequest{Namespace: "ns", Pod: "p"}, &Session{}, func([]byte) {}, opts)
	if err == nil || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
	if ae := apierr.As(err); ae.Code != apierr.NotFound {
		t.Fatalf("code=%v", ae.Code)
	}
}

// Input sent before the exec stream starts (the UI types right after
// OpenExec returns) is kept in order, and input given to a bash attempt
// that turns out missing is replayed into the /bin/sh fallback.
func TestExecEarlyInputSurvivesStartAndFallback(t *testing.T) {
	r := NewRegistry(func(event.Event) {})
	t.Cleanup(func() { r.CloseAll() })
	release := make(chan struct{})
	got := make(chan string, 1)
	var attempts atomic.Int32
	opts := fakeFactory(func(ctx context.Context, u *url.URL, o remotecommand.StreamOptions) error {
		if attempts.Add(1) == 1 {
			<-release // input arrives while bash is "starting"
			return errors.New(`exec: "/bin/bash": no such file or directory`)
		}
		buf := make([]byte, len("ab\ncd\n"))
		if _, err := io.ReadFull(o.Stdin, buf); err != nil {
			return err
		}
		got <- u.Query().Get("command") + ":" + string(buf)
		return nil
	})
	gate := make(chan struct{})
	var gateOnce, releaseOnce sync.Once
	openGate := func() { gateOnce.Do(func() { close(gate) }) }
	openRelease := func() { releaseOnce.Do(func() { close(release) }) }
	// Runs before CloseAll (LIFO), so a failed assertion cannot hang it.
	t.Cleanup(func() { openGate(); openRelease() })
	id, err := r.Start(context.Background(), "c1", "exec", func(ctx context.Context, s *Session) error {
		<-gate // the handler is not installed yet
		return ExecWith(ctx, &rest.Config{}, testKube(t), ExecRequest{Namespace: "ns", Pod: "p"}, s, func([]byte) {}, opts)
	})
	require.NoError(t, err)
	if err := r.Input(id, []byte("ab\n")); err != nil {
		t.Fatalf("early input refused: %v", err)
	}
	openGate()
	waitFor(t, func() bool { return attempts.Load() == 1 })
	if err := r.Input(id, []byte("cd\n")); err != nil {
		t.Fatal(err)
	}
	openRelease()
	select {
	case s := <-got:
		if s != "/bin/sh:ab\ncd\n" {
			t.Fatalf("fallback got %q", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fallback never received the input")
	}
}

func TestLogsSessionsRefuseInput(t *testing.T) {
	r := NewRegistry(func(event.Event) {})
	t.Cleanup(func() { r.CloseAll() })
	id, err := r.Start(context.Background(), "c1", "logs", func(ctx context.Context, _ *Session) error {
		<-ctx.Done()
		return nil
	})
	require.NoError(t, err)
	if ae := apierr.As(r.Input(id, []byte("x"))); ae == nil || ae.Code != apierr.Invalid {
		t.Fatalf("logs input: %v", ae)
	}
}
