// Package applog is Spar's local application log and crash capture. Everything
// stays on this machine, under <SPAR_HOME>/logs, readable by the user only:
// spar.log (JSON, rotated) and one crash-<UTC time>.log per crash. Nothing is
// ever sent anywhere.
package applog

import (
	"bytes"
	"context"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"

	"golang.org/x/term"
	"k8s.io/klog/v2"
)

const (
	// LevelEnv raises the log level: SPAR_LOG_LEVEL=debug.
	LevelEnv = "SPAR_LOG_LEVEL"

	fileName = "spar.log"
	maxSize  = 10 << 20
	keep     = 5
)

// Dir is the log directory under the config directory home.
func Dir(home string) string { return filepath.Join(home, "logs") }

// Setup makes the log in Dir(home) the slog default (and with it the log
// package's output) and klog's destination, teed to stderr when that is a
// terminal, and captures fatal crashes into the same directory. The returned
// func closes both and is for process exit.
//
// Parts that cannot be set up are left as they were: the error says which, and
// the func is valid regardless.
func Setup(home string) (func(), error) {
	dir := Dir(home)
	file, err := openRotating(dir, fileName, maxSize, keep)
	if err != nil {
		return func() {}, err
	}
	var w io.Writer = file
	if term.IsTerminal(int(os.Stderr.Fd())) {
		w = io.MultiWriter(file, os.Stderr)
	}
	level := slog.LevelInfo
	if os.Getenv(LevelEnv) == "debug" {
		level = slog.LevelDebug
	}
	logger := newLogger(w, level)
	slog.SetDefault(logger)
	// The Helm SDK reports values it cannot merge, contents included, through
	// the log package: its records are dropped. The path of the caller, which
	// Llongfile adds, is how they are told apart.
	log.SetFlags(log.Llongfile)
	log.SetOutput(dropHelm{log.Writer()})
	// client-go logs through klog.
	klog.SetSlogLogger(slog.New(quiet{logger.With("component", "klog").Handler()}))

	stopCrashes, err := captureCrashes(dir)
	if err != nil {
		stopCrashes = func() {}
	}
	return func() {
		stopCrashes()
		_ = file.Close()
	}, err
}

// newLogger returns the JSON logger writing to w, with secrets masked.
func newLogger(w io.Writer, level slog.Level) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level, ReplaceAttr: redact}))
}

// dropHelm is the log package's output without the records of the Helm SDK.
// It expects the Llongfile flag and removes the "file:line: " it adds.
type dropHelm struct{ next io.Writer }

func (d dropHelm) Write(p []byte) (int, error) {
	file, message, found := bytes.Cut(p, []byte(": "))
	switch {
	case !found:
		return d.next.Write(p)
	case bytes.Contains(file, []byte("helm.sh/helm/")):
		return len(p), nil
	}
	if _, err := d.next.Write(message); err != nil {
		return 0, err
	}
	return len(p), nil
}

// quiet demotes Info records to Debug. It is for klog, which reports client-go
// chatter (and, indistinguishably, its warnings) as Info; errors keep their
// level.
type quiet struct{ slog.Handler }

func demote(l slog.Level) slog.Level {
	if l > slog.LevelDebug && l <= slog.LevelInfo {
		return slog.LevelDebug
	}
	return l
}

func (q quiet) Enabled(ctx context.Context, l slog.Level) bool {
	return q.Handler.Enabled(ctx, demote(l))
}

func (q quiet) Handle(ctx context.Context, r slog.Record) error {
	r.Level = demote(r.Level)
	return q.Handler.Handle(ctx, r)
}

func (q quiet) WithAttrs(attrs []slog.Attr) slog.Handler { return quiet{q.Handler.WithAttrs(attrs)} }

func (q quiet) WithGroup(name string) slog.Handler { return quiet{q.Handler.WithGroup(name)} }
