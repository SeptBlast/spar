package ops

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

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
	id := r.Start(context.Background(), "logs", func(ctx context.Context, s *Session) error {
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
	id := r.Start(context.Background(), "exec", func(ctx context.Context, s *Session) error {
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
	id := r.Start(context.Background(), "exec", func(ctx context.Context, s *Session) error {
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
	id := r.Start(context.Background(), "logs", func(ctx context.Context, s *Session) error {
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
	r.Start(context.Background(), "logs", func(ctx context.Context, s *Session) error {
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
	r.Start(context.Background(), "logs", func(ctx context.Context, s *Session) error {
		return context.Canceled
	})
	if e := c.next(t); e.Error != nil {
		t.Fatalf("event = %+v", e)
	}
}

func TestPanicReportedAsInternal(t *testing.T) {
	c := newCollector()
	r := NewRegistry(c.emit)
	r.Start(context.Background(), "logs", func(ctx context.Context, s *Session) error {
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
		r.Start(context.Background(), "logs", func(ctx context.Context, s *Session) error {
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
	r.Start(ctx, "logs", func(ctx context.Context, s *Session) error {
		<-ctx.Done()
		return ctx.Err()
	})
	cancel()
	if e := c.next(t); e.Error != nil {
		t.Fatalf("event = %+v", e)
	}
}

func TestStartAfterCloseAllIsClosedImmediately(t *testing.T) {
	c := newCollector()
	r := NewRegistry(c.emit)
	r.CloseAll()
	ran := make(chan struct{}, 1)
	id := r.Start(context.Background(), "exec", func(ctx context.Context, s *Session) error {
		ran <- struct{}{}
		return nil
	})
	if id == "" {
		t.Fatal("empty id")
	}
	e := c.next(t)
	if e.Type != "session-closed" || e.SessionID != id || e.Error == nil ||
		e.Error.Code != apierr.Internal || e.Error.Message != "shutting down" {
		t.Fatalf("event = %+v", e)
	}
	select {
	case <-ran:
		t.Fatal("run must not be called after CloseAll")
	default:
	}
	if r.Count() != 0 {
		t.Fatalf("count = %d", r.Count())
	}
}
