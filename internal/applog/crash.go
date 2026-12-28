package applog

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	crashPrefix = "crash-"
	crashSuffix = ".log"
	crashStamp  = "20060102T150405.000000000Z"
	// seenMarker holds the time of the newest acknowledged crash.
	seenMarker  = "crash-seen"
	keepCrashes = 10
)

// Crash is one captured crash report.
type Crash struct {
	Path string
	// Time is when the report was written, not when that run started.
	Time time.Time
	// Seen is whether Acknowledge covered it.
	Seen bool
}

// captureCrashes sends the runtime's report of a fatal panic or crash to a new
// file in dir. The runtime needs the file open beforehand, so every run has
// one; it is removed again when empty, by the returned func or else by a later
// run. A lock held for the life of the process stops one instance removing
// another's.
func captureCrashes(dir string) (func(), error) {
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	sweep(dir)
	name := filepath.Join(dir, crashPrefix+time.Now().UTC().Format(crashStamp)+crashSuffix)
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // a timestamped name under dir
	if err != nil {
		return nil, fmt.Errorf("create crash report: %w", err)
	}
	// The runtime duplicates the descriptor, which keeps the lock after Close.
	defer func() { _ = f.Close() }()
	err = errors.Join(f.Chmod(0o600), lock(f))
	if err == nil {
		err = debug.SetCrashOutput(f, debug.CrashOptions{})
	}
	if err != nil {
		_ = os.Remove(name) //nolint:gosec // the report just created under dir
		return nil, fmt.Errorf("capture crashes: %w", err)
	}
	return func() {
		_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
		if fi, err := os.Stat(name); err == nil && fi.Size() == 0 { //nolint:gosec // the report created above
			_ = os.Remove(name) //nolint:gosec // as above
		}
	}, nil
}

func lock(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) //nolint:gosec // a descriptor fits an int
}

// sweep removes the empty files of earlier runs and all but the newest
// keepCrashes reports.
func sweep(dir string) {
	reports, empty, err := crashFiles(dir)
	if err != nil {
		return
	}
	for _, name := range empty {
		f, err := os.Open(name) //nolint:gosec // listed from dir
		if err != nil {
			continue
		}
		if lock(f) == nil { // else a running instance owns it
			_ = os.Remove(name)
		}
		_ = f.Close()
	}
	for _, c := range reports[min(len(reports), keepCrashes):] {
		_ = os.Remove(c.Path)
	}
}

// crashFiles lists dir's reports, newest first, and its empty crash files.
func crashFiles(dir string) (reports []Crash, empty []string, err error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("list crash reports: %w", err)
	}
	for _, e := range entries {
		n := e.Name()
		stamp := strings.TrimSuffix(strings.TrimPrefix(n, crashPrefix), crashSuffix)
		if n != crashPrefix+stamp+crashSuffix {
			continue
		}
		if _, err := time.Parse(crashStamp, stamp); err != nil {
			continue
		}
		fi, err := e.Info()
		if err != nil || !fi.Mode().IsRegular() {
			continue // removed meanwhile, or not ours
		}
		path := filepath.Join(dir, n)
		if fi.Size() == 0 {
			empty = append(empty, path)
			continue
		}
		reports = append(reports, Crash{Path: path, Time: fi.ModTime()})
	}
	slices.SortFunc(reports, func(a, b Crash) int { return b.Time.Compare(a.Time) })
	return reports, empty, nil
}

// LastCrash returns the newest report in dir, or nil when there is none.
func LastCrash(dir string) (*Crash, error) {
	reports, _, err := crashFiles(dir)
	if err != nil || len(reports) == 0 {
		return nil, err
	}
	c := reports[0]
	b, err := os.ReadFile(filepath.Join(dir, seenMarker)) //nolint:gosec // a fixed name under the log directory
	if errors.Is(err, fs.ErrNotExist) {
		return &c, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read crash marker: %w", err)
	}
	// An unreadable time means nothing was acknowledged.
	seen, err := time.Parse(time.RFC3339Nano, string(b))
	c.Seen = err == nil && !c.Time.After(seen)
	return &c, nil
}

// Acknowledge marks the newest report in dir, and all before it, as seen.
func Acknowledge(dir string) error {
	c, err := LastCrash(dir)
	if err != nil || c == nil || c.Seen {
		return err
	}
	marker := filepath.Join(dir, seenMarker)
	if err := os.WriteFile(marker, []byte(c.Time.UTC().Format(time.RFC3339Nano)), 0o600); err != nil {
		return fmt.Errorf("write crash marker: %w", err)
	}
	return os.Chmod(marker, 0o600)
}
