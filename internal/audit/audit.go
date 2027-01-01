// Package audit records mutating, exec and other sensitive operations as
// append-only JSON lines.
package audit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"sync"
	"time"
)

// Entry is a single audit record. Result is "ok", "error" or, for an AI
// request that was stopped, "cancelled".
type Entry struct {
	TS        time.Time `json:"ts"`
	User      string    `json:"user"`
	Cluster   string    `json:"cluster"`
	Verb      string    `json:"verb"`
	Group     string    `json:"group"`
	Version   string    `json:"version"`
	Resource  string    `json:"resource"`
	Namespace string    `json:"namespace"`
	Name      string    `json:"name"`
	// Container and Command describe exec and log sessions.
	Container string   `json:"container,omitempty"`
	Command   []string `json:"command,omitempty"`
	// Detail describes what a configuration change changed.
	Detail string `json:"detail,omitempty"`
	// Provider, Model, Feature and the token counts describe an AI request.
	Provider     string `json:"provider,omitempty"`
	Model        string `json:"model,omitempty"`
	Feature      string `json:"feature,omitempty"`
	InputTokens  int    `json:"inputTokens,omitempty"`
	OutputTokens int    `json:"outputTokens,omitempty"`
	Result       string `json:"result"`
	Error        string `json:"error,omitempty"`
	// AppVersion is the Spar version that wrote the entry.
	AppVersion string `json:"appVersion,omitempty"`
}

// Logger receives audit entries.
type Logger interface {
	Record(Entry) error
}

const (
	// maxFileSize is the size a log file may not exceed before rotating.
	maxFileSize = 10 << 20
	// backups is how many rotated files (path.1 .. path.N) are kept.
	backups = 5
)

// FileLogger appends entries to a file, one JSON object per line, rotating it
// by size.
type FileLogger struct {
	path    string
	maxSize int64

	mu   sync.Mutex
	f    *os.File
	size int64
}

// NewFileLogger opens (or creates) path for append-only writes. The file is
// restricted to mode 0600, including when it already existed with looser perms.
func NewFileLogger(path string) (*FileLogger, error) {
	f, size, err := open(path)
	if err != nil {
		return nil, err
	}
	return &FileLogger{path: path, maxSize: maxFileSize, f: f, size: size}, nil
}

func open(path string) (*os.File, int64, error) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // audit log path under SPAR_HOME
	if err != nil {
		return nil, 0, err
	}
	err = f.Chmod(0o600)
	var st fs.FileInfo
	if err == nil {
		st, err = f.Stat()
	}
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	return f, st.Size(), nil
}

// Record writes e as a single JSON line. A zero TS is set to the current UTC
// time. A failed rotation is returned, but e is still written.
func (l *FileLogger) Record(e Entry) error {
	if e.TS.IsZero() {
		e.TS = time.Now().UTC()
	}
	return l.Append(e)
}

// Append writes v as one JSON line, rotating like Record.
func (l *FileLogger) Append(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')

	l.mu.Lock()
	defer l.mu.Unlock()
	var rerr error
	if l.size > 0 && l.size+int64(len(b)) > l.maxSize {
		if err := l.rotate(); err != nil {
			rerr = fmt.Errorf("rotate audit log: %w", err)
		}
	}
	n, err := l.f.Write(b)
	l.size += int64(n)
	return errors.Join(rerr, err)
}

// rotate shifts path.i to path.i+1 (dropping the oldest), moves path to
// path.1 and opens a new path. On failure l.f stays usable. Callers hold l.mu.
func (l *FileLogger) rotate() error {
	backup := func(i int) string { return fmt.Sprintf("%s.%d", l.path, i) }
	for i := backups - 1; i >= 1; i-- {
		if err := os.Rename(backup(i), backup(i+1)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := os.Rename(l.path, backup(1)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, size, err := open(l.path)
	if err != nil {
		return errors.Join(err, os.Rename(backup(1), l.path))
	}
	_ = l.f.Close()
	l.f, l.size = f, size
	return nil
}

// Close closes the underlying file.
func (l *FileLogger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f.Close()
}

// CurrentUser returns the OS username, falling back to $USER and then "unknown".
func CurrentUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	if v := os.Getenv("USER"); v != "" {
		return v
	}
	return "unknown"
}
