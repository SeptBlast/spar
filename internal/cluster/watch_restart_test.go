package cluster

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	testingclock "k8s.io/utils/clock/testing"

	"github.com/SeptBlast/spar/internal/config"
)

type fakeWatcher struct {
	events chan fsnotify.Event
	errs   chan error
}

func (w *fakeWatcher) Add(string) error              { return nil }
func (w *fakeWatcher) Close() error                  { return nil }
func (w *fakeWatcher) Events() <-chan fsnotify.Event { return w.events }
func (w *fakeWatcher) Errors() <-chan error          { return w.errs }

func TestWatchRestartsAfterErrorAndCatchesUp(t *testing.T) {
	p := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	fc := testingclock.NewFakeClock(time.Unix(1000, 0))
	m := NewManager(&config.Config{}, []string{p}, nil, ManagerOptions{Clock: fc})
	t.Cleanup(m.Close)
	created := make(chan *fakeWatcher, 4)
	m.newWatcher = func() (fileWatcher, error) {
		w := &fakeWatcher{events: make(chan fsnotify.Event), errs: make(chan error)}
		created <- w
		return w, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Watch(ctx) }()

	first := <-created
	appendContext(t, p, "b") // no event is delivered for it
	first.errs <- errors.New("event queue overflow")
	require.Eventually(t, fc.HasWaiters, 2*time.Second, time.Millisecond)
	assert.Len(t, m.List(), 1)
	fc.Step(rewatchFirst)
	<-created
	require.Eventually(t, func() bool { return len(m.List()) == 2 }, 2*time.Second, time.Millisecond)

	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
}
