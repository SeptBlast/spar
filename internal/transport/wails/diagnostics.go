package wails

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/applog"
	"github.com/SeptBlast/spar/internal/config"
)

// openFolder shows dir in Finder; tests replace it.
var openFolder = func(ctx context.Context, dir string) error {
	return exec.CommandContext(ctx, "/usr/bin/open", dir).Run() //nolint:gosec // argv, no shell; dir is Spar's log directory
}

// DiagnosticsInfo tells the UI where the local logs are and whether Spar
// crashed.
type DiagnosticsInfo struct {
	LogDir    string     `json:"logDir"`
	LastCrash *CrashInfo `json:"lastCrash,omitempty"`
}

// CrashInfo is the newest captured crash report.
type CrashInfo struct {
	Path string `json:"path"`
	// Time is RFC 3339, UTC.
	Time string `json:"time"`
	Seen bool   `json:"seen"`
}

// local runs a desktop-only call on the log directory. It does not need the
// backend, so diagnostics still work when startup failed.
func local[T any](f func(dir string) (T, error)) (v T, err error) {
	defer func() {
		if r := recover(); r != nil {
			var zero T
			v, err = zero, panicErr(r)
		}
	}()
	home, err := config.Dir()
	if err != nil {
		return v, wrap(err)
	}
	v, err = f(applog.Dir(home))
	if err != nil {
		var zero T
		return zero, wrap(apierr.New(apierr.Internal, "%v", err))
	}
	return v, nil
}

// DiagnosticsInfo is desktop-only.
func (a *App) DiagnosticsInfo() (DiagnosticsInfo, error) {
	return local(func(dir string) (DiagnosticsInfo, error) {
		info := DiagnosticsInfo{LogDir: dir}
		c, err := applog.LastCrash(dir)
		if err != nil || c == nil {
			return info, err
		}
		info.LastCrash = &CrashInfo{Path: c.Path, Time: c.Time.UTC().Format(time.RFC3339), Seen: c.Seen}
		return info, nil
	})
}

// OpenLogsFolder is desktop-only: it shows the log directory in Finder.
func (a *App) OpenLogsFolder() error {
	_, err := local(func(dir string) (struct{}, error) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return struct{}{}, fmt.Errorf("create log directory: %w", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		if err := openFolder(ctx, dir); err != nil {
			return struct{}{}, fmt.Errorf("open log directory: %w", err)
		}
		return struct{}{}, nil
	})
	return err
}

// AcknowledgeCrash is desktop-only: it marks the last crash as seen.
func (a *App) AcknowledgeCrash() error {
	_, err := local(func(dir string) (struct{}, error) { return struct{}{}, applog.Acknowledge(dir) })
	return err
}
