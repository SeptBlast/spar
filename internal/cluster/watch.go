package cluster

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
)

const watchDebounce = 300 * time.Millisecond

// Restart delays after a watcher failure.
const (
	rewatchFirst = time.Second
	rewatchCap   = 30 * time.Second
)

// fileWatcher is the part of fsnotify.Watcher that Watch uses.
type fileWatcher interface {
	Add(dir string) error
	Close() error
	Events() <-chan fsnotify.Event
	Errors() <-chan error
}

type fsWatcher struct{ *fsnotify.Watcher }

func (w fsWatcher) Events() <-chan fsnotify.Event { return w.Watcher.Events }
func (w fsWatcher) Errors() <-chan error          { return w.Watcher.Errors }

func newFSWatcher() (fileWatcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	return fsWatcher{w}, nil
}

var errWatcherClosed = errors.New("watcher closed")

// Watch reloads the manager's sources when kubeconfig files change. It
// watches each source's parent directory (so rename-on-save and file creation
// are seen) plus every directory source, and debounces bursts of events into
// a single Reload. SetSources restarts it on the new sources. A failed
// watcher is replaced after a bounded backoff, followed by a catch-up Reload.
// It blocks until ctx is done.
func (m *Manager) Watch(ctx context.Context) error {
	var backoff time.Duration
	failed := false
	for {
		restart, err := m.watchOnce(ctx, failed, &backoff)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if restart {
			failed = false
			continue
		}
		failed = true
		backoff = min(max(backoff*2, rewatchFirst), rewatchCap)
		slog.Warn("cluster: kubeconfig watcher failed; restarting", "err", err, "in", backoff)
		t := m.opts.Clock.NewTimer(backoff)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C():
		}
	}
}

// watchOnce watches the current sources until ctx is done, the watcher fails,
// or SetSources asks for a restart (restart true). With catchUp it reloads
// once the watches are in place. An event resets backoff.
func (m *Manager) watchOnce(ctx context.Context, catchUp bool, backoff *time.Duration) (restart bool, _ error) {
	w, err := m.newWatcher()
	if err != nil {
		return false, err
	}
	defer func() { _ = w.Close() }()

	current := m.Sources()
	sources := make([]string, 0, len(current))
	added := map[string]bool{}
	add := func(dir string) {
		if added[dir] {
			return
		}
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			return // not there yet: skip without error
		}
		if w.Add(dir) == nil {
			added[dir] = true
		}
	}
	for _, s := range current {
		s = filepath.Clean(s)
		sources = append(sources, s)
		add(filepath.Dir(s))
		add(s) // no-op unless s is a directory
	}

	relevant := func(name string) bool {
		name = filepath.Clean(name)
		for _, s := range sources {
			if name == s || filepath.Dir(name) == s {
				return true
			}
		}
		return false
	}

	debounce := m.debounce
	if debounce <= 0 {
		debounce = watchDebounce
	}
	timer := m.opts.Clock.NewTimer(debounce)
	timer.Stop()
	defer timer.Stop()
	armed := false

	if catchUp {
		m.reloadCount.Add(1)
		m.Reload()
	}

	for {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-m.rewatch:
			return true, nil
		case err, ok := <-w.Errors():
			if !ok {
				return false, errWatcherClosed
			}
			return false, err
		case ev, ok := <-w.Events():
			if !ok {
				return false, errWatcherClosed
			}
			*backoff = 0
			if ev.Op == fsnotify.Chmod || !relevant(ev.Name) {
				continue
			}
			add(filepath.Clean(ev.Name)) // a directory source created after start
			if armed && !timer.Stop() {
				select {
				case <-timer.C():
				default:
				}
			}
			timer.Reset(debounce)
			armed = true
		case <-timer.C():
			armed = false
			if err := ctx.Err(); err != nil {
				return false, err // cancelled while the timer fired: do not reload
			}
			m.reloadCount.Add(1)
			m.Reload()
		}
	}
}
