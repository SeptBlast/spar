package applog

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

// rotating is an append-only log file that, before a write would take it past
// max bytes, renames itself to <path>.1 (shifting older files up to
// <path>.<keep>, dropping the oldest) and starts afresh.
type rotating struct {
	path string
	max  int64
	keep int

	mu   sync.Mutex
	f    *os.File // nil after Close, or when reopening failed
	size int64
	done bool
}

// openRotating opens dir/name, making dir 0700 and the file 0600.
func openRotating(dir, name string, limit int64, keep int) (*rotating, error) {
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	r := &rotating{path: filepath.Join(dir, name), max: limit, keep: keep}
	if err := r.open(); err != nil {
		return nil, err
	}
	return r, nil
}

// privateDir creates dir, or tightens an existing one, to mode 0700.
func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil { //nolint:gosec // the log directory under SPAR_HOME
		return fmt.Errorf("create log directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // a directory needs the execute bit; 0700 is owner-only
		return fmt.Errorf("restrict log directory: %w", err)
	}
	return nil
}

func (r *rotating) open() error {
	f, err := os.OpenFile(r.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open log: %w", err)
	}
	fi, err := f.Stat()
	if err == nil {
		err = f.Chmod(0o600) // an existing file keeps its mode otherwise
	}
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("open log: %w", err)
	}
	r.f, r.size = f, fi.Size()
	return nil
}

// Write appends p, which is never split across files.
func (r *rotating) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done {
		return 0, fs.ErrClosed
	}
	if r.f != nil && r.size > 0 && r.size+int64(len(p)) > r.max {
		// A failed shift leaves the current file in place; keep logging to it.
		_ = r.f.Close()
		r.f = nil
		r.shift()
	}
	if r.f == nil {
		if err := r.open(); err != nil {
			return 0, err
		}
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	return n, err
}

func (r *rotating) shift() {
	for i := r.keep - 1; i >= 0; i-- {
		from := r.path
		if i > 0 {
			from = fmt.Sprintf("%s.%d", r.path, i)
		}
		if err := os.Rename(from, fmt.Sprintf("%s.%d", r.path, i+1)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return
		}
	}
}

// Close closes the file; later writes fail.
func (r *rotating) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.done = true
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}
