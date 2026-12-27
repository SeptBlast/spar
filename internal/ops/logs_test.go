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
	"unicode/utf8"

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
	// Far below MaxBatch: only the interval can flush these lines. The reader
	// may not have queued all three when the clock first steps, so the lines
	// can arrive over several interval flushes; they must arrive in order.
	joined := func() string {
		var all []string
		for _, batch := range sink.snapshot() {
			all = append(all, batch...)
		}
		return strings.Join(all, ",")
	}
	deadline := time.Now().Add(5 * time.Second)
	for joined() != "a,b,c" {
		if time.Now().After(deadline) {
			t.Fatalf("lines not flushed on interval: got %v", sink.snapshot())
		}
		if fc.HasWaiters() {
			fc.Step(50 * time.Millisecond)
		}
		time.Sleep(time.Millisecond)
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
	want := strings.Repeat("x", 64<<10) + "…[truncated]"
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

func streamOne(t *testing.T, in string) []string {
	t.Helper()
	sink := &batchSink{}
	err := StreamLogs(context.Background(), nil, LogsRequest{}, sink.emit, LogOptions{
		Clock: clocktesting.NewFakeClock(time.Unix(0, 0)),
		open:  openReader(strings.NewReader(in)),
	})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, b := range sink.snapshot() {
		out = append(out, b...)
	}
	return out
}

func TestLogsTruncationKeepsValidUTF8(t *testing.T) {
	// Offsets limit-1 .. limit-3 put the cut inside a 2-, 3- and 3-byte rune respectively.
	for _, tc := range []struct{ name, r string }{{"two-byte", "é"}, {"three-byte", "日"}} {
		for pad := 0; pad < len(tc.r); pad++ {
			in := strings.Repeat("a", maxLogLine-1-pad) + strings.Repeat(tc.r, 10) + "\n"
			lines := streamOne(t, in)
			if len(lines) != 1 {
				t.Fatalf("%s/%d: got %d lines", tc.name, pad, len(lines))
			}
			got := lines[0]
			if !utf8.ValidString(got) || !strings.HasSuffix(got, truncatedSuffix) {
				t.Fatalf("%s/%d: valid=%v suffix=%v", tc.name, pad, utf8.ValidString(got), strings.HasSuffix(got, truncatedSuffix))
			}
			if n := len(strings.TrimSuffix(got, truncatedSuffix)); n > maxLogLine {
				t.Fatalf("%s/%d: body %d bytes", tc.name, pad, n)
			}
		}
	}
}

func TestLogsBatchByteBudget(t *testing.T) {
	for _, tc := range []struct {
		name    string
		lineLen int
		lines   int
		want    []int // lines per batch
	}{
		{"full lines", maxLogLine, 40, []int{16, 16, 8}},
		{"budget not divisible", 60 << 10, 40, []int{17, 17, 6}},
		{"small lines bound by count", 10, 600, []int{500, 100}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &batchSink{}
			err := StreamLogs(context.Background(), nil, LogsRequest{}, sink.emit, LogOptions{
				Clock: clocktesting.NewFakeClock(time.Unix(0, 0)),
				open:  openReader(strings.NewReader(strings.Repeat(strings.Repeat("z", tc.lineLen)+"\n", tc.lines))),
			})
			if err != nil {
				t.Fatal(err)
			}
			var got []int
			for _, b := range sink.snapshot() {
				size := 0
				for _, l := range b {
					size += len(l)
				}
				if size > maxBatchBytes {
					t.Fatalf("batch of %d bytes", size)
				}
				got = append(got, len(b))
			}
			if fmt.Sprint(got) != fmt.Sprint(tc.want) {
				t.Fatalf("batches %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLogsLineExactlyAtLimitNotTruncated(t *testing.T) {
	body := strings.Repeat("y", 64<<10)
	lines := streamOne(t, body+"\nnext\n")
	if len(lines) != 2 || lines[0] != body || lines[1] != "next" {
		t.Fatalf("got %d lines, first len %d", len(lines), len(lines[0]))
	}
}
