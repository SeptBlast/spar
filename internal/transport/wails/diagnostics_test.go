package wails

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/apierr"
)

func fakeOpenFolder(t *testing.T, f func(dir string) error) {
	t.Helper()
	orig := openFolder
	openFolder = func(_ context.Context, dir string) error { return f(dir) }
	t.Cleanup(func() { openFolder = orig })
}

func TestDiagnosticsReportsAndAcknowledgesCrash(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SPAR_HOME", home)
	logs := filepath.Join(home, "logs")
	a := New(nil) // diagnostics work without a backend

	got, err := a.DiagnosticsInfo()
	require.NoError(t, err)
	assert.Equal(t, DiagnosticsInfo{LogDir: logs}, got)

	require.NoError(t, os.MkdirAll(logs, 0o700))
	path := filepath.Join(logs, "crash-20260102T030405.000000000Z.log")
	require.NoError(t, os.WriteFile(path, []byte("panic"), 0o600))
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	require.NoError(t, os.Chtimes(path, at, at))

	got, err = a.DiagnosticsInfo()
	require.NoError(t, err)
	assert.Equal(t, &CrashInfo{Path: path, Time: "2026-01-02T03:04:05Z"}, got.LastCrash)

	require.NoError(t, a.AcknowledgeCrash())
	got, err = a.DiagnosticsInfo()
	require.NoError(t, err)
	require.NotNil(t, got.LastCrash)
	assert.True(t, got.LastCrash.Seen)
}

func TestOpenLogsFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SPAR_HOME", home)
	var opened string
	fakeOpenFolder(t, func(dir string) error {
		opened = dir
		return nil
	})
	require.NoError(t, New(nil).OpenLogsFolder())
	assert.Equal(t, filepath.Join(home, "logs"), opened)
	assert.DirExists(t, opened)
}

func TestOpenLogsFolderFailuresAreJSON(t *testing.T) {
	t.Setenv("SPAR_HOME", t.TempDir())
	for name, f := range map[string]func(string) error{
		"error": func(string) error { return errors.New("no Finder") },
		"panic": func(string) error { panic("no Finder") },
	} {
		t.Run(name, func(t *testing.T) {
			fakeOpenFolder(t, f)
			err := New(nil).OpenLogsFolder()
			require.Error(t, err)
			var got apierr.Error
			require.NoError(t, json.Unmarshal([]byte(err.Error()), &got))
			assert.Equal(t, apierr.Internal, got.Code)
			assert.Contains(t, got.Message, "no Finder")
		})
	}
}
