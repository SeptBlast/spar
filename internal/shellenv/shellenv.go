// Package shellenv completes the environment of a GUI-launched process from
// the user's login shell. An app opened from Finder or the Dock gets a minimal
// PATH, so kubeconfig exec credential plugins (aws, kubelogin,
// gke-gcloud-auth-plugin) would not be found. Environment values are never
// logged.
package shellenv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// timeout bounds the login shell run.
const timeout = 3 * time.Second

// marker precedes the environment dump, so anything the shell's startup files
// print is ignored.
const marker = "__SPAR_ENV__"

// passThrough are the variables besides PATH taken from the login shell, and
// only when the process does not have them already.
var passThrough = []string{
	"KUBECONFIG",
	"AWS_PROFILE", "AWS_CONFIG_FILE", "AWS_SHARED_CREDENTIALS_FILE",
	"GOOGLE_APPLICATION_CREDENTIALS", "CLOUDSDK_CONFIG",
	"AZURE_CONFIG_DIR",
}

type system struct {
	getenv func(string) string
	setenv func(key, value string) error
	run    func(ctx context.Context, shell string) ([]byte, error)
	home   func() (string, error)
	isDir  func(string) bool
}

// Apply merges the login shell's PATH (and the passThrough variables) into the
// process environment, plus the usual tool directories that exist. It does
// nothing when the process was evidently started from a terminal. It must run
// before anything reads the environment. An error means the shell could not be
// read; the fallback directories have been added nevertheless.
func Apply(ctx context.Context) error {
	return apply(ctx, system{
		getenv: os.Getenv,
		setenv: os.Setenv,
		run:    runShell,
		home:   os.UserHomeDir,
		isDir: func(p string) bool {
			fi, err := os.Stat(p)
			return err == nil && fi.IsDir()
		},
	})
}

func apply(ctx context.Context, s system) error {
	if rich(s.getenv) {
		return nil
	}
	shell := s.getenv("SHELL")
	if shell == "" {
		shell = "/bin/zsh"
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, runErr := s.run(ctx, shell)
	// A startup file may make the shell exit non-zero after the dump, so the
	// output decides whether this worked.
	env, ok := parse(out)
	var err error
	if !ok {
		err = errors.New("login shell printed no environment")
		if runErr != nil {
			err = fmt.Errorf("run login shell: %w", runErr)
		}
	}

	var fallback []string
	home, herr := s.home()
	candidates := []string{"/opt/homebrew/bin", "/usr/local/bin"}
	if herr == nil {
		candidates = append(candidates, filepath.Join(home, ".local", "bin"), filepath.Join(home, "bin"))
	}
	for _, d := range candidates {
		if s.isDir(d) {
			fallback = append(fallback, d)
		}
	}
	if path := mergePath(env["PATH"], s.getenv("PATH"), strings.Join(fallback, string(os.PathListSeparator))); path != "" {
		if serr := s.setenv("PATH", path); serr != nil {
			return fmt.Errorf("set PATH: %w", serr)
		}
	}
	for _, k := range passThrough {
		if v := env[k]; v != "" && s.getenv(k) == "" {
			if serr := s.setenv(k, v); serr != nil {
				return fmt.Errorf("set %s: %w", k, serr)
			}
		}
	}
	return err
}

// rich reports whether the process already has a terminal's environment.
func rich(getenv func(string) string) bool {
	if getenv("TERM_PROGRAM") != "" {
		return true
	}
	dirs := filepath.SplitList(getenv("PATH"))
	return slices.Contains(dirs, "/opt/homebrew/bin") || slices.Contains(dirs, "/usr/local/bin")
}

// parse reads the NUL-separated environment that follows the last marker.
func parse(out []byte) (map[string]string, bool) {
	i := bytes.LastIndex(out, []byte(marker+"\n"))
	if i < 0 {
		return nil, false
	}
	env := map[string]string{}
	// Only NUL-terminated records: a killed shell may leave a cut-off one.
	for rec := range bytes.SplitAfterSeq(out[i+len(marker)+1:], []byte{0}) {
		if len(rec) == 0 || rec[len(rec)-1] != 0 {
			continue
		}
		if k, v, ok := strings.Cut(string(rec[:len(rec)-1]), "="); ok {
			env[k] = v
		}
	}
	return env, len(env) > 0
}

// mergePath joins PATH lists in order of precedence, dropping duplicates and
// entries that are not absolute.
func mergePath(lists ...string) string {
	seen := map[string]bool{}
	var out []string
	for _, l := range lists {
		for _, d := range filepath.SplitList(l) {
			if !filepath.IsAbs(d) || seen[d] {
				continue
			}
			seen[d] = true
			out = append(out, d)
		}
	}
	return strings.Join(out, string(os.PathListSeparator))
}

// runShell dumps the environment of an interactive login shell. Stdin is the
// null device, so a startup file that prompts gets EOF.
func runShell(ctx context.Context, shell string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, shell, "-l", "-i", "-c", "echo "+marker+"; /usr/bin/env -0") //nolint:gosec // the user's own login shell, fixed arguments
	// A process started by a startup file may keep the output pipe open.
	cmd.WaitDelay = 500 * time.Millisecond
	return cmd.Output()
}
