package applog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/klog/v2"
)

func mode(t *testing.T, path string) fs.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	require.NoError(t, err)
	return fi.Mode().Perm()
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

func TestRotationKeepsNewestFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	r, err := openRotating(dir, "spar.log", 10, 2)
	require.NoError(t, err)
	for i := range 5 {
		_, err := fmt.Fprintf(r, "record-%d\n", i)
		require.NoError(t, err)
	}
	require.NoError(t, r.Close())

	path := filepath.Join(dir, "spar.log")
	assert.Equal(t, "record-4\n", read(t, path))
	assert.Equal(t, "record-3\n", read(t, path+".1"))
	assert.Equal(t, "record-2\n", read(t, path+".2"))
	assert.NoFileExists(t, path+".3")
	for _, p := range []string{path, path + ".1", path + ".2"} {
		assert.Equal(t, fs.FileMode(0o600), mode(t, p), p)
	}
	_, err = r.Write([]byte("late"))
	assert.ErrorIs(t, err, fs.ErrClosed)
}

func TestOpenTightensModesAndCountsExistingSize(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	require.NoError(t, os.Mkdir(dir, 0o755))
	path := filepath.Join(dir, "spar.log")
	require.NoError(t, os.WriteFile(path, []byte("previous\n"), 0o644))

	r, err := openRotating(dir, "spar.log", 10, 2)
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o700), mode(t, dir))
	assert.Equal(t, fs.FileMode(0o600), mode(t, path))

	_, err = r.Write([]byte("next\n"))
	require.NoError(t, err)
	require.NoError(t, r.Close())
	assert.Equal(t, "previous\n", read(t, path+".1"))
	assert.Equal(t, "next\n", read(t, path))
}

func TestRedaction(t *testing.T) {
	const jwt = "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ4In0.c2lnbmF0dXJl"
	var buf bytes.Buffer
	l := newLogger(&buf, slog.LevelInfo)
	l.With("Authorization", "s3cr3t-with").Info("call with Bearer s3cr3t-msg failed",
		"token", "s3cr3t-token",
		"refresh_Token", 12345,
		"userPassword", "s3cr3t-pw",
		"client-key-data", "s3cr3t-key",
		"clientCertificateData", "s3cr3t-cert",
		slog.Group("secret", "value", "s3cr3t-group"),
		"header", "Bearer s3cr3t-header",
		"id", jwt,
		"err", errors.New("rejected "+jwt),
		"map", map[string]any{"password": "s3cr3t-map", "list": []string{"Bearer s3cr3t-list"}},
		"cluster", "prod-1",
		"count", 3,
	)
	out := buf.String()
	assert.NotContains(t, out, "s3cr3t")
	assert.NotContains(t, out, "12345")
	assert.NotContains(t, out, "eyJ")

	var got map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
	assert.Equal(t, "prod-1", got["cluster"])
	assert.InDelta(t, 3, got["count"], 0)
	assert.Equal(t, "rejected [REDACTED]", got["err"])
	assert.Equal(t, "call with [REDACTED] failed", got["msg"])
	assert.Equal(t, "INFO", got["level"])
}

func TestSetupRoutesSlogAndKlog(t *testing.T) {
	prev, out, flags := slog.Default(), log.Writer(), log.Flags()
	t.Cleanup(func() {
		klog.ClearLogger()
		slog.SetDefault(prev)
		log.SetOutput(out)
		log.SetFlags(flags)
	})
	for _, tc := range []struct {
		env     string
		verbose bool
	}{{"", false}, {"debug", true}} {
		t.Setenv(LevelEnv, tc.env)
		home := t.TempDir()
		stop, err := Setup(home)
		require.NoError(t, err)
		slog.Debug("spar-debug")
		slog.Info("spar-info")
		klog.Info("klog-info")
		klog.ErrorS(errors.New("boom"), "klog-error")
		klog.Flush()
		stop()

		got := read(t, filepath.Join(home, "logs", "spar.log"))
		assert.Contains(t, got, "spar-info")
		assert.Contains(t, got, "klog-error")
		assert.Equal(t, tc.verbose, strings.Contains(got, "spar-debug"), tc.env)
		assert.Equal(t, tc.verbose, strings.Contains(got, "klog-info"), tc.env)
		// A clean exit leaves no crash file behind.
		left, err := filepath.Glob(filepath.Join(home, "logs", "crash-*"))
		require.NoError(t, err)
		assert.Empty(t, left)
	}
}

const crashChildEnv = "APPLOG_TEST_CRASH_DIR"

// TestCrashChild is the process TestCrashIsCapturedAndAcknowledged kills.
func TestCrashChild(t *testing.T) {
	dir := os.Getenv(crashChildEnv)
	if dir == "" {
		t.Skip("helper process")
	}
	_, err := captureCrashes(dir)
	require.NoError(t, err)
	go panic("spar-test-crash")
	select {}
}

func TestCrashIsCapturedAndAcknowledged(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	c, err := LastCrash(dir)
	require.NoError(t, err)
	assert.Nil(t, c)
	require.NoError(t, Acknowledge(dir))

	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCrashChild$")
	cmd.Env = append(os.Environ(), crashChildEnv+"="+dir)
	require.Error(t, cmd.Run())

	c, err = LastCrash(dir)
	require.NoError(t, err)
	require.NotNil(t, c)
	assert.False(t, c.Seen)
	assert.Equal(t, fs.FileMode(0o600), mode(t, c.Path))
	assert.Contains(t, read(t, c.Path), "spar-test-crash")

	require.NoError(t, Acknowledge(dir))
	c, err = LastCrash(dir)
	require.NoError(t, err)
	assert.True(t, c.Seen)
	assert.Equal(t, fs.FileMode(0o600), mode(t, filepath.Join(dir, seenMarker)))

	// A later crash is unseen again, even from a run that started earlier.
	later := filepath.Join(dir, "crash-20000101T000000.000000000Z.log")
	require.NoError(t, os.WriteFile(later, []byte("panic"), 0o600))
	require.NoError(t, os.Chtimes(later, time.Time{}, c.Time.Add(time.Second)))
	c, err = LastCrash(dir)
	require.NoError(t, err)
	assert.Equal(t, later, c.Path)
	assert.False(t, c.Seen)
}

func TestStartupSweepsEmptyAndOldCrashFiles(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	file := func(i int, content string) string {
		at := base.Add(time.Duration(i) * time.Hour)
		p := filepath.Join(dir, crashPrefix+at.Format(crashStamp)+crashSuffix)
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
		require.NoError(t, os.Chtimes(p, at, at))
		return p
	}
	reports := make([]string, keepCrashes+2)
	for i := range reports {
		reports[i] = file(i, "panic")
	}
	stale := file(100, "")
	// Another running instance holds its empty file locked.
	live := file(101, "")
	f, err := os.Open(live)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	require.NoError(t, lock(f))

	sweep(dir)

	assert.NoFileExists(t, stale)
	assert.FileExists(t, live)
	for i, p := range reports {
		if i < 2 {
			assert.NoFileExists(t, p)
		} else {
			assert.FileExists(t, p)
		}
	}
}
