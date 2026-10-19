package cluster

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
)

const watchDebounce = 300 * time.Millisecond

// Watch reloads the manager's sources when kubeconfig files change. It
// watches each source's parent directory (so rename-on-save and file creation
// are seen) plus every directory source, and debounces bursts of events into
// a single Reload. It blocks until ctx is done or the watcher fails.
func (m *Manager) Watch(ctx context.Context) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer func() { _ = w.Close() }()

	sources := make([]string, 0, len(m.sources))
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
	for _, s := range m.sources {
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

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err, ok := <-w.Errors:
			if !ok {
				return nil
			}
			return err
		case ev, ok := <-w.Events:
			if !ok {
				return nil
			}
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
				return err // cancelled while the timer fired: do not reload
			}
			m.reloadCount.Add(1)
			m.Reload()
		}
	}
}
