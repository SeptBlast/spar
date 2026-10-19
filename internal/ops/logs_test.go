package ops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	clocktesting "k8s.io/utils/clock/testing"

	"github.com/SeptBlast/spar/internal/apierr"
)

type batchSink struct {
	mu      sync.Mutex
	batches [][]string
}

func (s *batchSink) emit(lines []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.batches = append(s.batches, lines)
}

func (s *batchSink) snapshot() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]string(nil), s.batches...)
}

func openReader(r io.Reader) func(context.Context) (io.ReadCloser, error) {
	return func(context.Context) (io.ReadCloser, error) { return io.NopCloser(r), nil }
}

func TestLogsFlushOnMaxBatch(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 1200; i++ {
		fmt.Fprintf(&sb, "line %d\n", i)
	}
	sink := &batchSink{}
	err := StreamLogs(context.Background(), nil, LogsRequest{}, sink.emit, LogOptions{
		Clock: clocktesting.NewFakeClock(time.Unix(0, 0)),
		open:  openReader(strings.NewReader(sb.String())),
	})
	if err != nil {
		t.Fatal(err)
	}
	b := sink.snapshot()
	if len(b) != 3 || len(b[0]) != 500 || len(b[1]) != 500 || len(b[2]) != 200 {
		t.Fatalf("unexpected batches: %d", len(b))
	}
	if b[0][0] != "line 0" || b[2][199] != "line 1199" {
		t.Fatalf("bad content %q %q", b[0][0], b[2][199])
	}
}

func TestLogsFlushOnInterval(t *testing.T) {
	pr, pw := io.Pipe()
	fc := clocktesting.NewFakeClock(time.Unix(0, 0))
	sink := &batchSink{}
	done := make(chan error, 1)
	go func() {
		done <- StreamLogs(context.Background(), nil, LogsRequest{}, sink.emit, LogOptions{Clock: fc, open: openReader(pr)})
	}()
	if _, err := pw.Write([]byte("a\nb\nc\n")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(sink.snapshot()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no batch flushed on interval")
		}
		if fc.HasWaiters() {
			fc.Step(50 * time.Millisecond)
		}
		time.Sleep(time.Millisecond)
	}
	b := sink.snapshot()
	if len(b) != 1 || strings.Join(b[0], ",") != "a,b,c" {
		t.Fatalf("got %v", b)
	}
	_ = pw.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestLogsLongLineTruncated(t *testing.T) {
	in := strings.Repeat("x", 3<<20) + "\nshort\r\n"
	sink := &batchSink{}
	err := StreamLogs(context.Background(), nil, LogsRequest{}, sink.emit, LogOptions{
		Clock: clocktesting.NewFakeClock(time.Unix(0, 0)),
		open:  openReader(strings.NewReader(in)),
	})
	if err != nil {
		t.Fatal(err)
	}
	b := sink.snapshot()
	if len(b) != 1 || len(b[0]) != 2 {
		t.Fatalf("got %d batches", len(b))
	}
	want := strings.Repeat("x", 1<<20) + "…[truncated]"
	if b[0][0] != want {
		t.Fatalf("long line wrong, len=%d", len(b[0][0]))
	}
	if b[0][1] != "short" {
		t.Fatalf("got %q", b[0][1])
	}
}

func TestLogsAPIErrorSurfacesAsInvalid(t *testing.T) {
	open := func(context.Context) (io.ReadCloser, error) {
		return nil, apierrors.NewBadRequest("container not started")
	}
	err := StreamLogs(context.Background(), nil, LogsRequest{}, func([]string) {}, LogOptions{open: open})
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Code != apierr.Invalid || !strings.Contains(ae.Message, "container not started") {
		t.Fatalf("got %v", err)
	}
}

func TestLogsCancelReturnsCtxErrAndClosesStream(t *testing.T) {
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	closed := make(chan struct{})
	open := func(context.Context) (io.ReadCloser, error) {
		return closeNotifier{pr, func() { close(closed) }}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- StreamLogs(ctx, nil, LogsRequest{}, func([]string) {}, LogOptions{
			Clock: clocktesting.NewFakeClock(time.Unix(0, 0)), open: open,
		})
	}()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("stream not closed")
	}
}

type closeNotifier struct {
	io.ReadCloser
	f func()
}

func (c closeNotifier) Close() error { c.f(); return c.ReadCloser.Close() }
