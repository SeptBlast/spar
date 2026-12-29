// Package ops owns long-running operations (log streams, shell sessions).
package ops

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"sync"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/event"
)

// MaxSessions caps the live sessions of a Registry.
const MaxSessions = 64

// Session is a single long-running operation. Kind is "logs", "exec" or
// "drain".
type Session struct {
	ID      string
	Kind    string
	Cluster string

	cancel context.CancelFunc

	mu     sync.Mutex
	input  func([]byte) error
	resize func(cols, rows uint16) error
	// pending is exec input received before an input handler was set: the
	// UI may type as soon as OpenExec returns, before the stream starts.
	pending []byte
}

// maxPendingInput bounds input buffered before a shell is ready.
const maxPendingInput = 64 << 10

// SetInput installs the handler that receives UI input for this session.
func (s *Session) SetInput(f func([]byte) error) {
	s.mu.Lock()
	s.input = f
	s.mu.Unlock()
}

// SetResize installs the handler that receives terminal resizes.
func (s *Session) SetResize(f func(cols, rows uint16) error) {
	s.mu.Lock()
	s.resize = f
	s.mu.Unlock()
}

// TakeInput installs the input handler and returns the input buffered
// before it, in order; the caller delivers that first.
func (s *Session) TakeInput(f func([]byte) error) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.input = f
	p := s.pending
	s.pending = nil
	return p
}

// write sends b to the input handler, or buffers it for an exec session
// whose handler is not installed yet.
func (s *Session) write(b []byte) error {
	s.mu.Lock()
	f := s.input
	if f == nil {
		defer s.mu.Unlock()
		if s.Kind != "exec" {
			return apierr.New(apierr.Invalid, "session does not accept input")
		}
		if len(s.pending)+len(b) > maxPendingInput {
			return apierr.New(apierr.Invalid, "shell is not ready yet")
		}
		s.pending = append(s.pending, b...)
		return nil
	}
	s.mu.Unlock()
	return f(b)
}

func (s *Session) inputFn() func([]byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.input
}

func (s *Session) resizeFn() func(cols, rows uint16) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resize
}

// Registry tracks live sessions and emits session-closed when they end.
type Registry struct {
	emit event.Emitter

	mu       sync.Mutex
	sessions map[string]*Session
	wg       sync.WaitGroup
	closed   bool // set by CloseAll; later Starts end immediately
}

// NewRegistry returns an empty registry that reports lifecycle events to emit.
func NewRegistry(emit event.Emitter) *Registry {
	return &Registry{emit: emit, sessions: map[string]*Session{}}
}

// randRead is crypto/rand.Read; tests replace it.
var randRead = rand.Read

func newID() (string, error) {
	b := make([]byte, 8)
	if _, err := randRead(b); err != nil {
		return "", apierr.New(apierr.Internal, "generate session id: %v", err)
	}
	return hex.EncodeToString(b), nil
}

// Start registers a session of cluster, runs run in a goroutine and returns
// the ID. When run returns, the session is removed and session-closed is
// emitted. It fails with invalid once MaxSessions are live. After CloseAll,
// run is never called: the session is closed at once with an internal
// "shutting down" error.
func (r *Registry) Start(parent context.Context, cluster, kind string, run func(ctx context.Context, s *Session) error) (string, error) {
	ctx, cancel := context.WithCancel(parent)
	s := &Session{Kind: kind, Cluster: cluster, cancel: cancel}

	r.mu.Lock()
	if !r.closed && len(r.sessions) >= MaxSessions {
		r.mu.Unlock()
		cancel()
		return "", apierr.New(apierr.Invalid, "too many open sessions")
	}
	for {
		id, err := newID()
		if err != nil {
			r.mu.Unlock()
			cancel()
			return "", err
		}
		if _, taken := r.sessions[id]; !taken {
			s.ID = id
			break
		}
	}
	if r.closed {
		r.mu.Unlock()
		cancel()
		// Emitted asynchronously so the caller learns the ID first.
		go r.emit(event.Event{Type: "session-closed", SessionID: s.ID,
			Error: apierr.New(apierr.Internal, "shutting down")})
		return s.ID, nil
	}
	r.sessions[s.ID] = s
	r.wg.Add(1)
	r.mu.Unlock()

	go func() {
		defer r.wg.Done()
		err := safeRun(ctx, s, run)
		cancel()

		r.mu.Lock()
		delete(r.sessions, s.ID)
		r.mu.Unlock()

		ev := event.Event{Type: "session-closed", SessionID: s.ID}
		if err != nil && !errors.Is(err, context.Canceled) {
			ev.Error = apierr.As(err)
		}
		r.emit(ev)
	}()
	return s.ID, nil
}

// CloseCluster cancels the sessions of cluster whose kind is one of kinds
// (every kind when none is given). They are removed at once, so no further
// input reaches them; session-closed follows asynchronously.
func (r *Registry) CloseCluster(cluster string, kinds ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, s := range r.sessions {
		if s.Cluster != cluster || (len(kinds) > 0 && !slices.Contains(kinds, s.Kind)) {
			continue
		}
		delete(r.sessions, id)
		s.cancel()
	}
}

func safeRun(ctx context.Context, s *Session, run func(context.Context, *Session) error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = apierr.New(apierr.Internal, "session panicked: %v", p)
		}
	}()
	return run(ctx, s)
}

func (r *Registry) get(id string) (*Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.sessions[id]
	if !ok {
		return nil, apierr.New(apierr.NotFound, "session %s not found", id)
	}
	return s, nil
}

// Input forwards b to the session's input handler.
func (r *Registry) Input(id string, b []byte) error {
	s, err := r.get(id)
	if err != nil {
		return err
	}
	return s.write(b)
}

// Resize forwards a terminal resize to the session.
func (r *Registry) Resize(id string, cols, rows uint16) error {
	s, err := r.get(id)
	if err != nil {
		return err
	}
	f := s.resizeFn()
	if f == nil {
		return apierr.New(apierr.Invalid, "session does not support resize")
	}
	return f(cols, rows)
}

// Close cancels the session's context and returns without waiting.
func (r *Registry) Close(id string) error {
	s, err := r.get(id)
	if err != nil {
		return err
	}
	s.cancel()
	return nil
}

// CloseAll cancels every session and waits for all goroutines to exit.
// Sessions started afterwards close immediately.
func (r *Registry) CloseAll() {
	r.mu.Lock()
	r.closed = true
	for _, s := range r.sessions {
		s.cancel()
	}
	r.mu.Unlock()
	r.wg.Wait()
}

// Count returns the number of live sessions.
func (r *Registry) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sessions)
}
