package shellenv

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fake(env map[string]string, out string, runErr error, dirs ...string) system {
	return system{
		getenv: func(k string) string { return env[k] },
		setenv: func(k, v string) error { env[k] = v; return nil },
		run:    func(context.Context, string) ([]byte, error) { return []byte(out), runErr },
		home:   func() (string, error) { return "/home/u", nil },
		isDir: func(p string) bool {
			for _, d := range dirs {
				if d == p {
					return true
				}
			}
			return false
		},
	}
}

func TestApplyMergesShellPathAndUnsetVariables(t *testing.T) {
	env := map[string]string{"PATH": "/usr/bin:/bin", "AWS_PROFILE": "mine"}
	out := "banner\n" + marker + "\nPATH=/opt/tools/bin:/usr/bin:relative\x00KUBECONFIG=/k/a:/k/b\x00" +
		"AWS_PROFILE=shell\x00SECRET_TOKEN=x\x00AZURE_CONFIG_DIR=/cut-off"
	err := apply(t.Context(), fake(env, out, errors.New("exit status 1"), "/usr/local/bin", "/home/u/bin"))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"PATH":        "/opt/tools/bin:/usr/bin:/bin:/usr/local/bin:/home/u/bin",
		"KUBECONFIG":  "/k/a:/k/b",
		"AWS_PROFILE": "mine",
	}, env)
}

func TestApplyFailedShellStillAddsFallbacks(t *testing.T) {
	env := map[string]string{"PATH": "/usr/bin"}
	err := apply(t.Context(), fake(env, "", context.DeadlineExceeded, "/opt/homebrew/bin"))
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, "/usr/bin:/opt/homebrew/bin", env["PATH"])
}

func TestApplySkipsTerminalEnvironment(t *testing.T) {
	for _, env := range []map[string]string{
		{"PATH": "/usr/bin", "TERM_PROGRAM": "Apple_Terminal"},
		{"PATH": "/usr/bin:/usr/local/bin"},
		{"PATH": "/opt/homebrew/bin:/usr/bin"},
	} {
		s := fake(env, "", nil, "/home/u/bin")
		s.run = func(context.Context, string) ([]byte, error) {
			t.Error("shell must not run")
			return nil, nil
		}
		before := env["PATH"]
		require.NoError(t, apply(t.Context(), s))
		assert.Equal(t, before, env["PATH"])
	}
}

// writeShell writes an executable script standing in for the login shell.
func writeShell(t *testing.T, body string) string {
	t.Helper()
	if _, err := os.Stat("/bin/sh"); err != nil || testing.Short() {
		t.Skip("needs /bin/sh")
	}
	p := filepath.Join(t.TempDir(), "shell")
	require.NoError(t, os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o700))
	return p
}

// The script receives "-l -i -c <command>" and runs the command.
func TestRunShellDumpsEnvironment(t *testing.T) {
	t.Setenv("SPAR_SHELLENV_PROBE", "a=b\nc")
	out, err := runShell(t.Context(), writeShell(t, `echo noise; eval "$4"`))
	require.NoError(t, err)
	env, ok := parse(out)
	require.True(t, ok)
	assert.Equal(t, "a=b\nc", env["SPAR_SHELLENV_PROBE"])
}

func TestRunShellIsBounded(t *testing.T) {
	sh := writeShell(t, "sleep 30")
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := runShell(ctx, sh)
	require.Error(t, err)
	assert.Less(t, time.Since(start), 10*time.Second)
}
