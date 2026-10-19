// Package audit records mutating and exec operations as append-only JSON lines.
package audit

import (
	"encoding/json"
	"os"
	"os/user"
	"sync"
	"time"
)

// Entry is a single audit record. Result is "ok" or "error".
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
	Result    string    `json:"result"`
	Error     string    `json:"error,omitempty"`
}

// Logger receives audit entries.
type Logger interface {
	Record(Entry) error
}

// FileLogger appends entries to a file, one JSON object per line.
type FileLogger struct {
	mu sync.Mutex
	f  *os.File
}

// NewFileLogger opens (or creates) path for append-only writes. The file is
// restricted to mode 0600, including when it already existed with looser perms.
func NewFileLogger(path string) (*FileLogger, error) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &FileLogger{f: f}, nil
}

// Record writes e as a single JSON line. A zero TS is set to the current UTC time.
func (l *FileLogger) Record(e Entry) error {
	if e.TS.IsZero() {
		e.TS = time.Now().UTC()
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	b = append(b, '\n')

	l.mu.Lock()
	defer l.mu.Unlock()
	_, err = l.f.Write(b)
	return err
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
