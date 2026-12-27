// Package cluster loads kubeconfig contexts and builds clients for them.
package cluster

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/SeptBlast/spar/internal/apierr"
)

// Context is one kubeconfig context discovered from a source file.
type Context struct {
	ID   string // unique across all sources
	Name string // context name as written in File
	File string
	// Source is the configured path that produced the context: File for a
	// file source, the folder for a folder source.
	Source      string
	ClusterName string
	User        string
	Namespace   string
	Server      string
	// ExecAuth is true when the context's user gets credentials from an
	// exec plugin or auth-provider. Spar never re-runs such a plugin on its
	// own (no background retry): it may open a browser login.
	ExecAuth bool
}

// SourceError reports a kubeconfig source that could not be read.
type SourceError struct {
	Path string
	Err  *apierr.Error
}

// DefaultSources returns the $KUBECONFIG entries, else ~/.kube/config.
func DefaultSources() []string {
	if env := os.Getenv("KUBECONFIG"); env != "" {
		var out []string
		for _, p := range filepath.SplitList(env) {
			if p != "" {
				out = append(out, p)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return []string{filepath.Join(home, ".kube", "config")}
}

// LoadContexts reads every context from the given files and directories.
// Directories expand to their non-hidden regular files, sorted. Unreadable or
// malformed sources are reported as SourceErrors without affecting the rest.
// Output is ordered by source order, then context name.
func LoadContexts(paths []string) ([]Context, []SourceError) {
	var out []Context
	var errs []SourceError
	used := map[string]bool{}
	seen := map[string]bool{}

	for _, p := range paths {
		files, err := expand(p)
		if err != nil {
			errs = append(errs, SourceError{Path: p, Err: err})
			continue
		}
		for _, f := range files {
			// A file reached through two sources is loaded once, so one
			// context is never listed (and tagged) twice.
			abs := absPath(f)
			if seen[abs] {
				continue
			}
			seen[abs] = true
			cfg, lerr := clientcmd.LoadFromFile(f)
			if lerr != nil {
				code := apierr.Invalid
				if os.IsNotExist(lerr) {
					code = apierr.NotFound
				}
				errs = append(errs, SourceError{Path: f, Err: apierr.New(code, "%s: %v", f, lerr)})
				continue
			}
			names := make([]string, 0, len(cfg.Contexts))
			for n := range cfg.Contexts {
				names = append(names, n)
			}
			sort.Strings(names)
			for _, n := range names {
				c := cfg.Contexts[n]
				ctx := Context{
					Name: n, File: f, Source: p, ClusterName: c.Cluster, User: c.AuthInfo, Namespace: c.Namespace,
					ID: uniqueID(used, n, filepath.Base(f)),
				}
				if cl := cfg.Clusters[c.Cluster]; cl != nil {
					ctx.Server = cl.Server
				}
				if u := cfg.AuthInfos[c.AuthInfo]; u != nil {
					ctx.ExecAuth = u.Exec != nil || u.AuthProvider != nil
				}
				out = append(out, ctx)
			}
		}
	}
	return out, errs
}

func absPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return filepath.Clean(p)
}

// contextRef identifies a context independently of its load-order ID.
type contextRef struct{ file, name string }

func refOf(c Context) contextRef { return contextRef{file: absPath(c.File), name: c.Name} }

func uniqueID(used map[string]bool, name, base string) string {
	id := name
	if used[id] {
		id = name + "@" + base
		for i := 2; used[id]; i++ {
			id = fmt.Sprintf("%s@%s#%d", name, base, i)
		}
	}
	used[id] = true
	return id
}

func expand(p string) ([]string, *apierr.Error) {
	fi, err := os.Stat(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, apierr.New(apierr.NotFound, "%s: no such file or directory", p)
		}
		return nil, apierr.New(apierr.Internal, "%s: %v", p, err)
	}
	if !fi.IsDir() {
		return []string{p}, nil
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		return nil, apierr.New(apierr.Internal, "%s: %v", p, err)
	}
	var files []string
	for _, e := range entries {
		// Dot files (including Spar's temp files) and in-app write backups
		// are not kubeconfigs of their own.
		if strings.HasPrefix(e.Name(), ".") || strings.HasSuffix(e.Name(), backupSuffix) || strings.Contains(e.Name(), backupSuffix+".") || !e.Type().IsRegular() {
			continue
		}
		files = append(files, filepath.Join(p, e.Name()))
	}
	sort.Strings(files)
	return files, nil
}

// RESTConfigFor builds a rest.Config for c, loading only c.File and selecting
// c.Name (the original context name, not the deduplicated ID).
func RESTConfigFor(c Context) (*rest.Config, error) {
	cfg, err := clientcmd.LoadFromFile(c.File)
	if err != nil {
		return nil, err
	}
	return clientcmd.NewNonInteractiveClientConfig(*cfg, c.Name, &clientcmd.ConfigOverrides{}, nil).ClientConfig()
}
