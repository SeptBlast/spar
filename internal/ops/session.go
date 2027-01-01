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

// The session kinds that are interactive terminals.
const (
	KindExec      = "exec"
	KindDebug     = "debug"
	KindNodeShell = "nodeshell"
)

func interactive(kind string) bool {
	return kind == KindExec || kind == KindDebug || kind == KindNodeShell
}

// Session is a single long-running operation. Kind is "logs", "drain", "helm", "ai" or one
// of the terminal kinds "exec", "debug" and "nodeshell".
type Session struct {
	ID      string
	Kind    string
	Cluster string

	cancel context.CancelFunc

	mu     sync.Mutex
	input  func([]byte) error
	resize func(cols, rows uint16) error
	// pending is terminal input received before an input handler was set:
	// the UI may type as soon as Open* returns, before the stream starts.
	pending []byte
	// size is the last terminal size received before a resize handler was
	// set; a debug container or node shell may take a while to start.
	size *[2]uint16
}

// maxPendingInput bounds input buffered before a shell is ready.
const maxPendingInput = 64 << 10

// SetInput installs the handler that receives UI input for this session.
func (s *Session) SetInput(f func([]byte) error) {
	s.mu.Lock()
	s.input = f
	s.mu.Unlock()
}

// SetResize installs the handler that receives terminal resizes, after
// giving it the size buffered before it.
func (s *Session) SetResize(f func(cols, rows uint16) error) {
	// The handler is published only once nothing is buffered: a Resize in
	// the meantime is buffered too, so an older size never follows a newer.
	s.mu.Lock()
	for f != nil && s.size != nil {
		size := *s.size
		s.size = nil
		s.mu.Unlock()
		_ = f(size[0], size[1]) // only the terminal size: nothing to report
		s.mu.Lock()
	}
	s.resize, s.size = f, nil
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

// write sends b to the input handler, or buffers it for a terminal session
// whose handler is not installed yet.
func (s *Session) write(b []byte) error {
	s.mu.Lock()
	f := s.input
	if f == nil {
		defer s.mu.Unlock()
		if !interactive(s.Kind) {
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
// emitted. It fails with invalid once MaxSessions are live, and with an
// internal "shutting down" error after CloseAll; run is then never called, so
// a caller must not make changes that rely on it.
func (r *Registry) Start(parent context.Context, cluster, kind string, run func(ctx context.Context, s *Session) error) (string, error) {
	ctx, cancel := context.WithCancel(parent)
	s := &Session{Kind: kind, Cluster: cluster, cancel: cancel}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		cancel()
		return "", apierr.New(apierr.Internal, "shutting down")
	}
	if len(r.sessions) >= MaxSessions {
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

// CloseKinds cancels the sessions of every cluster whose kind is one of
// kinds; session-closed follows asynchronously.
func (r *Registry) CloseKinds(kinds ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, s := range r.sessions {
		if slices.Contains(kinds, s.Kind) {
			delete(r.sessions, id)
			s.cancel()
		}
	}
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
	s.mu.Lock()
	f := s.resize
	if f == nil {
		defer s.mu.Unlock()
		if s.Kind != KindDebug && s.Kind != KindNodeShell {
			return apierr.New(apierr.Invalid, "session does not support resize")
		}
		s.size = &[2]uint16{cols, rows}
		return nil
	}
	s.mu.Unlock()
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
// Starting a session afterwards fails.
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
