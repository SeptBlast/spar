package core

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/SeptBlast/spar/internal/apierr"
)

// Several Spar processes may share one config dir. Each one that opens node
// shells holds an flock on instances/<id>.lock while it runs, and labels its
// pods with the id, so that another never takes them for orphans. The kernel
// releases the lock of a crashed process.

const (
	instanceDir = "instances"
	lockSuffix  = ".lock"
)

func (c *Core) lockPath(id string) string {
	return filepath.Join(c.dir, instanceDir, id+lockSuffix)
}

// instanceID is this process's id, taking its lock on first use.
func (c *Core) instanceID() (string, error) {
	c.instanceMu.Lock()
	defer c.instanceMu.Unlock()
	if c.instanceLock != nil {
		return c.instance, nil
	}
	if err := os.MkdirAll(filepath.Join(c.dir, instanceDir), 0o700); err != nil {
		return "", apierr.New(apierr.Internal, "create instance directory: %v", err)
	}
	c.sweepInstances()
	// A concurrent sweep may take a new file between its creation and its
	// lock: then start over with another.
	for range 3 {
		id, err := randomID()
		if err != nil {
			return "", err
		}
		f, err := os.OpenFile(c.lockPath(id), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if err != nil {
			return "", apierr.New(apierr.Internal, "create instance lock: %v", err)
		}
		if tryLock(f) && samePath(f, c.lockPath(id)) {
			c.instance, c.instanceLock = id, f
			return id, nil
		}
		_ = f.Close()
	}
	return "", apierr.New(apierr.Internal, "lock this instance")
}

// releaseInstance removes this process's lock at shutdown.
func (c *Core) releaseInstance() {
	c.instanceMu.Lock()
	defer c.instanceMu.Unlock()
	if c.instanceLock == nil {
		return
	}
	_ = os.Remove(c.lockPath(c.instance))
	_ = c.instanceLock.Close()
	c.instanceLock, c.instance = nil, ""
}

// instanceGone reports that the process of id no longer runs, and removes its
// stale lock file. When that cannot be told, it is taken to run.
func (c *Core) instanceGone(id string) bool {
	if !validID(id) {
		return false
	}
	// One probe at a time: another goroutine's probe lock would look like a
	// running process.
	c.probeMu.Lock()
	defer c.probeMu.Unlock()
	path := c.lockPath(id)
	f, err := os.Open(path) //nolint:gosec // under SPAR_HOME; id is hex
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	if !tryLock(f) {
		return false
	}
	_ = os.Remove(path)
	return true
}

// sweepInstances removes the lock files of processes that no longer run.
func (c *Core) sweepInstances() {
	entries, err := os.ReadDir(filepath.Join(c.dir, instanceDir))
	if err != nil {
		return
	}
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), lockSuffix); ok {
			c.instanceGone(id)
		}
	}
}

// tryLock takes an exclusive flock on f without waiting. Closing f releases it.
func tryLock(f *os.File) bool {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil //nolint:gosec // a file descriptor fits an int
}

func samePath(f *os.File, path string) bool {
	a, err := f.Stat()
	if err != nil {
		return false
	}
	b, err := os.Stat(path)
	return err == nil && os.SameFile(a, b)
}

// randomID is 16 random bytes in hex, usable as a label value.
func randomID() (string, error) {
	raw := make([]byte, idBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", apierr.New(apierr.Internal, "generate id: %v", err)
	}
	return hex.EncodeToString(raw), nil
}

const idBytes = 16

func validID(id string) bool {
	raw, err := hex.DecodeString(id)
	return err == nil && len(raw) == idBytes
}
