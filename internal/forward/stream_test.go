package forward

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/streaming/pkg/httpstream"
)

// trackedStream records how it was torn down. Reset blocks until unblock is
// closed, as a write on a stalled socket does.
type trackedStream struct {
	httpstream.Stream
	unblock        chan struct{}
	reset, removed atomic.Bool
}

func (s *trackedStream) Close() error { return nil }
func (s *trackedStream) Reset() error {
	if s.unblock != nil {
		<-s.unblock
	}
	s.reset.Store(true)
	return nil
}

type streamConn struct {
	httpstream.Connection
	create func(http.Header) (httpstream.Stream, error)
}

func (c streamConn) CreateStream(h http.Header) (httpstream.Stream, error) { return c.create(h) }

func (c streamConn) RemoveStreams(streams ...httpstream.Stream) {
	for _, s := range streams {
		s.(*trackedStream).removed.Store(true)
	}
}

func streamOwner(timeout time.Duration) *running {
	return &running{m: NewManager(func(Forward) {}, Options{StreamTimeout: timeout}), ctx: context.Background()}
}

func TestStreamOpenedAfterTheTimeoutIsDiscarded(t *testing.T) {
	late := &trackedStream{}
	answer := make(chan struct{})
	conn := streamConn{create: func(http.Header) (httpstream.Stream, error) {
		<-answer
		return late, nil
	}}
	_, err := streamOwner(10*time.Millisecond).createStream(conn, http.Header{})
	require.Error(t, err)
	close(answer)
	require.Eventually(t, func() bool { return late.reset.Load() && late.removed.Load() }, time.Second, time.Millisecond)
}

func TestPartialStreamPairIsDiscardedWithoutBlocking(t *testing.T) {
	errorStream := &trackedStream{unblock: make(chan struct{})}
	conn := streamConn{create: func(h http.Header) (httpstream.Stream, error) {
		if h.Get(corev1.StreamType) == corev1.StreamTypeError {
			return errorStream, nil
		}
		return nil, errors.New("refused")
	}}
	done := make(chan error, 1)
	go func() {
		_, _, err := streamOwner(time.Minute).streams(conn, 80, 1)
		done <- err
	}()
	select {
	case err := <-done:
		require.Error(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("opening streams waited for the reset")
	}
	close(errorStream.unblock)
	require.Eventually(t, errorStream.reset.Load, time.Second, time.Millisecond)
	assert.True(t, errorStream.removed.Load())
}
