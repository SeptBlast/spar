package ops

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/event"
)

type collector struct {
	ch chan event.Event
}

func newCollector() *collector { return &collector{ch: make(chan event.Event, 16)} }

func (c *collector) emit(e event.Event) { c.ch <- e }

func (c *collector) next(t *testing.T) event.Event {
	t.Helper()
	select {
	case e := <-c.ch:
		return e
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for event")
		return event.Event{}
	}
}

// start is Start for tests that expect it to succeed.
func start(t *testing.T, r *Registry, ctx context.Context, cluster, kind string, run func(context.Context, *Session) error) string {
	t.Helper()
	id, err := r.Start(ctx, cluster, kind, run)
	require.NoError(t, err)
	return id
}

func code(t *testing.T, err error) apierr.Code {
	t.Helper()
	var ae *apierr.Error
	if !errors.As(err, &ae) {
		t.Fatalf("not an apierr: %v", err)
	}
	return ae.Code
}

func TestStartRunsAndClosesWithEvent(t *testing.T) {
	c := newCollector()
	r := NewRegistry(c.emit)
	release := make(chan struct{})
	id := start(t, r, context.Background(), "c1", "logs", func(ctx context.Context, s *Session) error {
		<-release
		return nil
	})
	if len(id) != 16 {
		t.Fatalf("id = %q", id)
	}
	if r.Count() != 1 {
		t.Fatalf("count = %d", r.Count())
	}
	close(release)
	e := c.next(t)
	if e.Type != "session-closed" || e.SessionID != id || e.Error != nil {
		t.Fatalf("event = %+v", e)
	}
	if r.Count() != 0 {
		t.Fatalf("count = %d", r.Count())
	}
}

func TestCloseCancelsContext(t *testing.T) {
	c := newCollector()
	r := NewRegistry(c.emit)
	id := start(t, r, context.Background(), "c1", "exec", func(ctx context.Context, s *Session) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if err := r.Close(id); err != nil {
		t.Fatal(err)
	}
	if e := c.next(t); e.SessionID != id {
		t.Fatalf("event = %+v", e)
	}
	if code(t, r.Close(id)) != apierr.NotFound {
		t.Fatal("want not_found on second close")
	}
}

func TestInputUnknownIsNotFound(t *testing.T) {
	r := NewRegistry(func(event.Event) {})
	if code(t, r.Input("nope", []byte("x"))) != apierr.NotFound {
		t.Fatal("input")
	}
	if code(t, r.Resize("nope", 1, 1)) != apierr.NotFound {
		t.Fatal("resize")
	}
}

func TestInputAndResizeDispatch(t *testing.T) {
	c := newCollector()
	r := NewRegistry(c.emit)
	ready := make(chan struct{})
	var got []byte
	id := start(t, r, context.Background(), "c1", "exec", func(ctx context.Context, s *Session) error {
		s.SetInput(func(b []byte) error { got = b; return nil })
		close(ready)
		<-ctx.Done()
		return nil
	})
	<-ready
	if err := r.Input(id, []byte("hi")); err != nil || string(got) != "hi" {
		t.Fatalf("input err=%v got=%q", err, got)
	}
	if code(t, r.Resize(id, 1, 2)) != apierr.Invalid {
		t.Fatal("resize without handler should be invalid")
	}
	r.CloseAll()
}

func TestInputWithoutHandlerIsInvalid(t *testing.T) {
	r := NewRegistry(func(event.Event) {})
	id := start(t, r, context.Background(), "c1", "logs", func(ctx context.Context, s *Session) error {
		<-ctx.Done()
		return nil
	})
	if code(t, r.Input(id, nil)) != apierr.Invalid {
		t.Fatal("want invalid")
	}
	r.CloseAll()
}

func TestRunErrorReportedOnClosed(t *testing.T) {
	c := newCollector()
	r := NewRegistry(c.emit)
	start(t, r, context.Background(), "c1", "logs", func(ctx context.Context, s *Session) error {
		return apierr.New(apierr.NotFound, "gone")
	})
	e := c.next(t)
	if e.Error == nil || e.Error.Code != apierr.NotFound {
		t.Fatalf("event = %+v", e)
	}
}

func TestCanceledIsNotAnError(t *testing.T) {
	c := newCollector()
	r := NewRegistry(c.emit)
	start(t, r, context.Background(), "c1", "logs", func(ctx context.Context, s *Session) error {
		return context.Canceled
	})
	if e := c.next(t); e.Error != nil {
		t.Fatalf("event = %+v", e)
	}
}

func TestPanicReportedAsInternal(t *testing.T) {
	c := newCollector()
	r := NewRegistry(c.emit)
	start(t, r, context.Background(), "c1", "logs", func(ctx context.Context, s *Session) error {
		panic("boom")
	})
	e := c.next(t)
	if e.Error == nil || e.Error.Code != apierr.Internal {
		t.Fatalf("event = %+v", e)
	}
	if r.Count() != 0 {
		t.Fatal("session not removed")
	}
}

func TestCloseAllWaits(t *testing.T) {
	var mu sync.Mutex
	exited := 0
	r := NewRegistry(func(event.Event) {})
	for i := 0; i < 5; i++ {
		start(t, r, context.Background(), "c1", "logs", func(ctx context.Context, s *Session) error {
			<-ctx.Done()
			time.Sleep(10 * time.Millisecond)
			mu.Lock()
			exited++
			mu.Unlock()
			return nil
		})
	}
	r.CloseAll()
	mu.Lock()
	defer mu.Unlock()
	if exited != 5 || r.Count() != 0 {
		t.Fatalf("exited=%d count=%d", exited, r.Count())
	}
}

func TestParentCancelEndsSession(t *testing.T) {
	c := newCollector()
	r := NewRegistry(c.emit)
	ctx, cancel := context.WithCancel(context.Background())
	start(t, r, ctx, "c1", "logs", func(ctx context.Context, s *Session) error {
		<-ctx.Done()
		return ctx.Err()
	})
	cancel()
	if e := c.next(t); e.Error != nil {
		t.Fatalf("event = %+v", e)
	}
}

// A caller that changes the cluster for a session must learn that it will
// never run.
func TestStartAfterCloseAllFails(t *testing.T) {
	r := NewRegistry(func(event.Event) {})
	r.CloseAll()
	ran := false
	id, err := r.Start(context.Background(), "c1", "exec", func(context.Context, *Session) error {
		ran = true
		return nil
	})
	if id != "" || code(t, err) != apierr.Internal || ran || r.Count() != 0 {
		t.Fatalf("id=%q err=%v ran=%t", id, err, ran)
	}
}

func block(ctx context.Context, _ *Session) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestCloseClusterFiltersByClusterAndKind(t *testing.T) {
	for _, tt := range []struct {
		name   string
		kinds  []string
		closed []string // of "a-exec", "a-logs", "b-exec"
	}{
		{"all kinds", nil, []string{"a-exec", "a-logs"}},
		{"exec only", []string{"exec"}, []string{"a-exec"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := newCollector()
			r := NewRegistry(c.emit)
			t.Cleanup(r.CloseAll)
			ids := map[string]string{
				"a-exec": start(t, r, context.Background(), "a", "exec", block),
				"a-logs": start(t, r, context.Background(), "a", "logs", block),
				"b-exec": start(t, r, context.Background(), "b", "exec", block),
			}
			r.CloseCluster("a", tt.kinds...)

			var want, got []string
			for _, n := range tt.closed {
				want = append(want, ids[n])
				// Gone at once: input no longer reaches it.
				assert.Equal(t, apierr.NotFound, code(t, r.Input(ids[n], []byte("x"))))
				got = append(got, c.next(t).SessionID)
			}
			assert.ElementsMatch(t, want, got)
			assert.Equal(t, 3-len(tt.closed), r.Count())
		})
	}
}

func TestStartRefusesBeyondCap(t *testing.T) {
	r := NewRegistry(func(event.Event) {})
	t.Cleanup(r.CloseAll)
	for range MaxSessions {
		start(t, r, context.Background(), "a", "logs", block)
	}
	id, err := r.Start(context.Background(), "a", "logs", block)
	assert.Empty(t, id)
	assert.Equal(t, apierr.Invalid, code(t, err))
	assert.Equal(t, "too many open sessions", err.(*apierr.Error).Message)
	assert.Equal(t, MaxSessions, r.Count())
}

func TestStartReturnsErrorWhenRandFails(t *testing.T) {
	orig := randRead
	randRead = func([]byte) (int, error) { return 0, errors.New("no entropy") }
	t.Cleanup(func() { randRead = orig })

	r := NewRegistry(func(event.Event) {})
	id, err := r.Start(context.Background(), "a", "logs", block)
	assert.Empty(t, id)
	assert.Equal(t, apierr.Internal, code(t, err))
	assert.Zero(t, r.Count())
}

// A debug container may take a while to start: what the terminal sends
// meanwhile reaches it.
func TestInputAndSizeBeforeADebugShellStarts(t *testing.T) {
	r := NewRegistry(func(event.Event) {})
	release := make(chan struct{})
	got := make(chan string, 2)
	id := start(t, r, context.Background(), "c1", KindDebug, func(ctx context.Context, s *Session) error {
		<-release
		got <- string(s.TakeInput(func([]byte) error { return nil }))
		s.SetResize(func(cols, rows uint16) error {
			got <- fmt.Sprintf("%dx%d", cols, rows)
			return nil
		})
		<-ctx.Done()
		return nil
	})
	if err := r.Input(id, []byte("ls")); err != nil {
		t.Fatal(err)
	}
	if err := r.Resize(id, 80, 24); err != nil {
		t.Fatal(err)
	}
	close(release)
	if in, size := <-got, <-got; in != "ls" || size != "80x24" {
		t.Fatalf("input %q size %q", in, size)
	}
	r.CloseAll()
}

// A resize that arrives while the buffered size is being delivered wins.
func TestSetResizeDeliversTheNewestSizeLast(t *testing.T) {
	r := NewRegistry(func(event.Event) {})
	defer r.CloseAll()
	ready := make(chan *Session, 1)
	id := start(t, r, context.Background(), "c1", KindDebug, func(ctx context.Context, s *Session) error {
		ready <- s
		<-ctx.Done()
		return nil
	})
	s := <-ready
	require.NoError(t, r.Resize(id, 80, 24))
	var got []uint16
	s.SetResize(func(cols, _ uint16) error {
		if cols == 80 {
			require.NoError(t, r.Resize(id, 120, 40))
		}
		got = append(got, cols)
		return nil
	})
	assert.Equal(t, []uint16{80, 120}, got)
}
