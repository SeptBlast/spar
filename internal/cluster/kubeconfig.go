// Package cluster loads kubeconfig contexts and builds clients for them.
package cluster

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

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
	// ClusterFile and UserFile are the files whose cluster and user entries
	// the context uses: File, or another file of the same $KUBECONFIG list.
	// Empty means File.
	ClusterFile string
	UserFile    string
	// Credential fingerprints the user entry, so a reload notices changed
	// credentials. It is a hash and holds no secret.
	Credential string
}

// SourceError reports a kubeconfig source that could not be read.
type SourceError struct {
	Path string
	Err  *apierr.Error
}

// DefaultSources returns the $KUBECONFIG entries, else ~/.kube/config.
func DefaultSources() []string {
	if out := kubeconfigList(); len(out) > 0 {
		return out
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return []string{filepath.Join(home, ".kube", "config")}
}

// kubeconfigList is the non-empty entries of $KUBECONFIG.
func kubeconfigList() []string {
	var out []string
	for _, p := range filepath.SplitList(os.Getenv("KUBECONFIG")) {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// loadedFile is one parsed kubeconfig file.
type loadedFile struct {
	path, source string
	cfg          *clientcmdapi.Config
}

// merged indexes, for the loaded files that are part of $KUBECONFIG, which
// file defines each name first: kubectl's merge rule.
type merged struct {
	member                   map[*clientcmdapi.Config]bool
	contexts, clusters, user map[string]*loadedFile
}

func mergeKubeconfig(files []loadedFile) merged {
	m := merged{
		member:   map[*clientcmdapi.Config]bool{},
		contexts: map[string]*loadedFile{}, clusters: map[string]*loadedFile{}, user: map[string]*loadedFile{},
	}
	byPath := make(map[string]*loadedFile, len(files))
	for i := range files {
		byPath[absPath(files[i].path)] = &files[i]
	}
	first := func(to map[string]*loadedFile, name string, f *loadedFile) {
		if to[name] == nil {
			to[name] = f
		}
	}
	for _, p := range kubeconfigList() {
		f := byPath[absPath(p)]
		if f == nil {
			continue
		}
		m.member[f.cfg] = true
		for n := range f.cfg.Contexts {
			first(m.contexts, n, f)
		}
		for n := range f.cfg.Clusters {
			first(m.clusters, n, f)
		}
		for n := range f.cfg.AuthInfos {
			first(m.user, n, f)
		}
	}
	return m
}

// definer picks the file whose entry name a context of f uses. The context
// kubectl would see (the first of its name) follows kubectl's merge; any other
// (kubectl hides it, Spar lists it) prefers its own file.
func definer(f *loadedFile, own, winner bool, first *loadedFile) *loadedFile {
	if first == nil || (own && !winner) {
		return f
	}
	return first
}

// LoadContexts reads every context from the given files and directories.
// Directories expand to their non-hidden regular files, sorted. Unreadable or
// malformed sources are reported as SourceErrors without affecting the rest.
// Output is ordered by source order, then context name.
func LoadContexts(paths []string) ([]Context, []SourceError) {
	var files []loadedFile
	var errs []SourceError
	seen := map[string]bool{}

	for _, p := range paths {
		expanded, err := expand(p)
		if err != nil {
			errs = append(errs, SourceError{Path: p, Err: err})
			continue
		}
		for _, f := range expanded {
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
			files = append(files, loadedFile{path: f, source: p, cfg: cfg})
		}
	}

	var out []Context
	used := map[string]bool{}
	mg := mergeKubeconfig(files)
	for i := range files {
		f := &files[i]
		names := make([]string, 0, len(f.cfg.Contexts))
		for n := range f.cfg.Contexts {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			c := f.cfg.Contexts[n]
			ctx := Context{
				Name: n, File: f.path, Source: f.source, ClusterName: c.Cluster, User: c.AuthInfo, Namespace: c.Namespace,
				ID: uniqueID(used, n, filepath.Base(f.path)), ClusterFile: f.path, UserFile: f.path,
			}
			clusterFrom, userFrom := f, f
			if mg.member[f.cfg] {
				winner := mg.contexts[n] == f
				clusterFrom = definer(f, f.cfg.Clusters[c.Cluster] != nil, winner, mg.clusters[c.Cluster])
				userFrom = definer(f, f.cfg.AuthInfos[c.AuthInfo] != nil, winner, mg.user[c.AuthInfo])
				ctx.ClusterFile, ctx.UserFile = clusterFrom.path, userFrom.path
			}
			if cl := clusterFrom.cfg.Clusters[c.Cluster]; cl != nil {
				ctx.Server = cl.Server
			}
			if u := userFrom.cfg.AuthInfos[c.AuthInfo]; u != nil {
				ctx.ExecAuth = u.Exec != nil || u.AuthProvider != nil
				ctx.Credential = fingerprint(u)
			}
			out = append(out, ctx)
		}
	}
	return out, errs
}

// fingerprint hashes what identifies a user entry's credentials. Tokens an
// auth-provider writes back into the file as it refreshes them are left out:
// they are not a change of identity.
func fingerprint(u *clientcmdapi.AuthInfo) string {
	c := u.DeepCopy()
	c.LocationOfOrigin = ""
	c.Extensions = nil
	if c.AuthProvider != nil {
		for _, k := range []string{"access-token", "expiry", "id-token", "refresh-token"} {
			delete(c.AuthProvider.Config, k)
		}
	}
	if c.Exec != nil {
		c.Exec.Config = nil // filled in by client-go, not from the user entry
	}
	b, err := json.Marshal(c) //nolint:gosec // hashed at once, never stored or logged
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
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

// Client-side rate limits for an interactive desktop app; client-go's
// defaults (5 and 10) stall detail views and large bulk actions.
const (
	clientQPS   = 50
	clientBurst = 100
)

// RESTConfigFor builds a rest.Config for c, selecting c.Name (the original
// context name, not the deduplicated ID) in c.File, with the cluster and user
// entries from ClusterFile and UserFile. Relative file paths resolve against
// the file that holds them. The loaded config is used for connecting only and
// never written back.
func RESTConfigFor(c Context) (*rest.Config, error) {
	cfg, err := clientcmd.LoadFromFile(c.File)
	if err != nil {
		return nil, err
	}
	if kc := cfg.Contexts[c.Name]; kc != nil {
		if c.ClusterFile != "" && c.ClusterFile != c.File {
			other, err := clientcmd.LoadFromFile(c.ClusterFile)
			if err != nil {
				return nil, err
			}
			if cl := other.Clusters[kc.Cluster]; cl != nil {
				cfg.Clusters[kc.Cluster] = cl
			}
		}
		if c.UserFile != "" && c.UserFile != c.File {
			other, err := clientcmd.LoadFromFile(c.UserFile)
			if err != nil {
				return nil, err
			}
			if u := other.AuthInfos[kc.AuthInfo]; u != nil {
				cfg.AuthInfos[kc.AuthInfo] = u
			}
		}
	}
	if err := clientcmd.ResolveLocalPaths(cfg); err != nil {
		return nil, err
	}
	rc, err := clientcmd.NewNonInteractiveClientConfig(*cfg, c.Name, &clientcmd.ConfigOverrides{}, nil).ClientConfig()
	if err != nil {
		return nil, err
	}
	rc.QPS, rc.Burst = clientQPS, clientBurst
	return rc, nil
}
