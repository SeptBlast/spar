package cluster

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/SeptBlast/spar/internal/apierr"
)

// Before each in-app write the current file is kept as
// <path>.bak.<UTC time>; the newest backupsKept are retained. Folder sources
// skip these (and plain .bak files).
const (
	backupSuffix = ".bak"
	backupLayout = "20060102T150405"
	backupsKept  = 5
)

// Sources returns a copy of the configured kubeconfig sources.
func (m *Manager) Sources() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.sources)
}

// SetSources replaces the kubeconfig sources, reloads the contexts (changed
// ones are dropped and reported, unchanged ones keep their connections) and
// makes a running Watch follow the new sources. It never connects.
func (m *Manager) SetSources(sources []string) {
	m.mu.Lock()
	m.sources = slices.Clone(sources)
	m.mu.Unlock()
	m.Reload()
	select {
	case m.rewatch <- struct{}{}:
	default: // a restart is already pending
	}
}

// KubeconfigFiles lists the files the sources expand to (a file source, or
// the regular files of a folder source), in source order. Missing sources
// are skipped.
func (m *Manager) KubeconfigFiles() []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range m.Sources() {
		files, err := expand(s)
		if err != nil {
			continue
		}
		for _, f := range files {
			f = filepath.Clean(f)
			if !seen[f] {
				seen[f] = true
				out = append(out, f)
			}
		}
	}
	return out
}

// allowedPath vets path for reading or writing. It must name one of
// KubeconfigFiles, resolve to an allowed target (see resolveTarget) and be a
// kubeconfig, so no other file in a source folder can be read or overwritten:
// it parses with at least one context, or it had contexts earlier in this run
// and has since broken. A path outside the sources, or a new file, is
// refused. It returns the resolved target with its content; cfg is nil when a
// known file no longer parses.
func (m *Manager) allowedPath(path string) (target string, content []byte, cfg *clientcmdapi.Config, err error) {
	if path == "" || !filepath.IsAbs(path) {
		return "", nil, nil, apierr.New(apierr.Forbidden, "%q is not a configured kubeconfig file", path)
	}
	clean := filepath.Clean(path)
	if !slices.Contains(m.KubeconfigFiles(), clean) {
		return "", nil, nil, apierr.New(apierr.Forbidden, "%q is not under a configured kubeconfig source", path)
	}
	if target, err = m.resolveTarget(clean); err != nil {
		return "", nil, nil, err
	}
	if content, err = os.ReadFile(target); err != nil { //nolint:gosec // target is a configured kubeconfig source, checked above
		return "", nil, nil, apierr.New(apierr.Internal, "read %s: %v", clean, err)
	}
	// The parse error is not reported: it can quote the file's content.
	cfg, perr := clientcmd.Load(content)
	if perr != nil {
		cfg = nil
	}
	if (cfg == nil || len(cfg.Contexts) == 0) && !m.isKnown(clean) {
		return "", nil, nil, apierr.New(apierr.Forbidden, "%q is not a kubeconfig file", clean)
	}
	return target, content, cfg, nil
}

func (m *Manager) isKnown(path string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.known[absPath(path)]
}

// resolveTarget follows p's symlinks. The target must be a regular file, and
// p must be a configured file source (whose link the user chose) or the
// target must lie in a configured folder source: a folder entry swapped for a
// link after it was listed cannot lead outside.
func (m *Manager) resolveTarget(p string) (string, error) {
	target, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", apierr.New(apierr.Internal, "resolve %s: %v", p, err)
	}
	st, err := os.Lstat(target)
	if err != nil {
		return "", apierr.New(apierr.Internal, "resolve %s: %v", p, err)
	}
	if !st.Mode().IsRegular() {
		return "", apierr.New(apierr.Forbidden, "%q is not a regular file", p)
	}
	for _, s := range m.Sources() {
		s = filepath.Clean(s)
		si, err := os.Stat(s)
		switch {
		case err != nil:
		case !si.IsDir():
			if s == p {
				return target, nil
			}
		default:
			if dir, err := filepath.EvalSymlinks(s); err == nil && filepath.Dir(target) == dir {
				return target, nil
			}
		}
	}
	return "", apierr.New(apierr.Forbidden, "%q links outside the configured kubeconfig sources", p)
}

// ReadKubeconfig returns the content of a configured kubeconfig file.
func (m *Manager) ReadKubeconfig(path string) (string, error) {
	_, b, _, err := m.allowedPath(path)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// WriteKubeconfig validates content as a kubeconfig, backs the current file
// up (mode 0600), then writes content atomically with mode 0600 and reloads
// the contexts. Invalid content returns invalid with the parse error and
// leaves the files untouched. Writes go to the symlink target when path is a
// symlink, so the link survives.
func (m *Manager) WriteKubeconfig(path, content string) error {
	if _, _, _, err := m.allowedPath(path); err != nil {
		return err
	}
	cfg, err := clientcmd.Load([]byte(content))
	if err != nil {
		return apierr.New(apierr.Invalid, "invalid kubeconfig: %v", err)
	}
	// An empty or context-less save would silently drop every cluster of
	// the file; removing a source is done in Settings instead.
	if len(cfg.Contexts) == 0 {
		return apierr.New(apierr.Invalid, "kubeconfig has no contexts; to stop using this file, remove it from Kubeconfig sources")
	}
	m.editMu.Lock()
	defer m.editMu.Unlock()
	return m.writeValidated(path, []byte(content), nil)
}

// writeValidated re-vets path at write time, backs it up, replaces it, runs
// written (when non-nil) and reloads. Callers hold m.editMu.
func (m *Manager) writeValidated(path string, content []byte, written func()) error {
	target, prev, _, err := m.allowedPath(path)
	if err != nil {
		return err
	}
	if err := m.writeBackup(target, prev); err != nil {
		return apierr.New(apierr.Internal, "back up %s: %v", path, err)
	}
	if err := WriteFileAtomic(target, content); err != nil {
		return apierr.New(apierr.Internal, "write %s: %v", path, err)
	}
	if written != nil {
		written()
	}
	m.Reload()
	return nil
}

// writeBackup stores prev as a timestamped backup of target and removes all
// but the newest backupsKept. A second write within one second takes the
// next free second, so no backup is overwritten and names stay ordered.
func (m *Manager) writeBackup(target string, prev []byte) error {
	dir, prefix := filepath.Dir(target), filepath.Base(target)+backupSuffix+"."
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var stamps []time.Time
	for _, e := range entries { // sorted by name, so by time
		if s, ok := strings.CutPrefix(e.Name(), prefix); ok {
			if t, err := time.Parse(backupLayout, s); err == nil {
				stamps = append(stamps, t)
			}
		}
	}
	now := m.opts.Clock.Now().UTC().Truncate(time.Second)
	if n := len(stamps); n > 0 && !now.After(stamps[n-1]) {
		now = stamps[n-1].Add(time.Second)
	}
	if err := WriteFileAtomic(filepath.Join(dir, prefix+now.Format(backupLayout)), prev); err != nil {
		return err
	}
	stamps = append(stamps, now)
	for _, t := range stamps[:max(0, len(stamps)-backupsKept)] {
		if err := os.Remove(filepath.Join(dir, prefix+t.Format(backupLayout))); err != nil {
			return err
		}
	}
	return nil
}

// ReadManaged reads a kubeconfig Spar itself owns, which may not exist: an
// empty config and nil content then. One that does not parse is a conflict.
func ReadManaged(path string) (*clientcmdapi.Config, []byte, error) {
	b, err := os.ReadFile(path) //nolint:gosec // a fixed file under Spar's home
	if errors.Is(err, os.ErrNotExist) {
		return clientcmdapi.NewConfig(), nil, nil
	}
	if err != nil {
		return nil, nil, apierr.New(apierr.Internal, "read %s: %v", path, err)
	}
	cfg, err := clientcmd.Load(b)
	if err != nil {
		return nil, nil, apierr.New(apierr.Conflict, "%s is not a valid kubeconfig; fix or remove it first", path)
	}
	return cfg, b, nil
}

// EditManaged changes kubeconfigs Spar itself owns, which may not exist yet
// or be under a source. seen maps each path to the content ReadManaged gave
// the caller, on which the user agreed to the change: a file that is no
// longer that is a conflict. The edit lock is held across reading, edit and
// writing, so no rename or delete can fall in between; each changed file is
// backed up, then replaced atomically with mode 0600 in a 0700 directory, and
// the contexts are reloaded. When edit fails nothing is written.
func (m *Manager) EditManaged(seen map[string][]byte, edit func(map[string]*clientcmdapi.Config) error) error {
	m.editMu.Lock()
	defer m.editMu.Unlock()
	paths := slices.Sorted(maps.Keys(seen))
	cfgs := map[string]*clientcmdapi.Config{}
	raw, before := map[string][]byte{}, map[string][]byte{}
	for _, path := range paths {
		cfg, b, err := ReadManaged(path)
		if err != nil {
			return err
		}
		if (b == nil) != (seen[path] == nil) || !bytes.Equal(b, seen[path]) {
			return apierr.New(apierr.Conflict, "%s changed in the meantime; nothing was written, try again", path)
		}
		cfgs[path] = cfg
		if b != nil {
			raw[path] = b
			if before[path], err = clientcmd.Write(*cfg); err != nil {
				return apierr.New(apierr.Internal, "encode kubeconfig: %v", err)
			}
		}
	}
	if err := edit(cfgs); err != nil {
		return err
	}
	defer m.Reload()
	for _, path := range paths {
		out, err := clientcmd.Write(*cfgs[path])
		if err != nil {
			return apierr.New(apierr.Internal, "encode kubeconfig: %v", err)
		}
		if raw[path] != nil && bytes.Equal(out, before[path]) {
			continue
		}
		dir := filepath.Dir(path)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return apierr.New(apierr.Internal, "create %s: %v", dir, err)
		}
		if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // a directory needs the execute bit; 0700 is owner-only
			return apierr.New(apierr.Internal, "restrict %s: %v", dir, err)
		}
		if raw[path] != nil {
			if err := m.writeBackup(path, raw[path]); err != nil {
				return apierr.New(apierr.Internal, "back up %s: %v", path, err)
			}
		}
		if err := WriteFileAtomic(path, out); err != nil {
			return apierr.New(apierr.Internal, "write %s: %v", path, err)
		}
	}
	return nil
}

// editKubeconfig loads path, applies edit and writes the result through the
// same backed-up path as WriteKubeconfig. written is passed to
// writeValidated.
func (m *Manager) editKubeconfig(path string, edit func(*clientcmdapi.Config) error, written func()) error {
	m.editMu.Lock()
	defer m.editMu.Unlock()
	_, _, cfg, err := m.allowedPath(path)
	if err != nil {
		return err
	}
	if cfg == nil {
		return apierr.New(apierr.Invalid, "%q is not a valid kubeconfig; fix it in the editor first", path)
	}
	if err := edit(cfg); err != nil {
		return err
	}
	out, err := clientcmd.Write(*cfg)
	if err != nil {
		return apierr.New(apierr.Internal, "encode kubeconfig: %v", err)
	}
	return m.writeValidated(path, out, written)
}

func contextIn(cfg *clientcmdapi.Config, path, name string) (*clientcmdapi.Context, error) {
	c, ok := cfg.Contexts[name]
	if !ok {
		return nil, apierr.New(apierr.NotFound, "context %q not found in %s", name, path)
	}
	return c, nil
}

// RenameContext renames a context in a configured kubeconfig file;
// current-context follows the rename. The new name must be free. The
// cluster's tags and hotbar slot follow it and are saved.
func (m *Manager) RenameContext(path, oldName, newName string) error {
	newName = strings.TrimSpace(newName)
	var listed []listedContext
	err := m.editKubeconfig(path, func(cfg *clientcmdapi.Config) error {
		c, err := contextIn(cfg, path, oldName)
		if err != nil {
			return err
		}
		if newName == "" {
			return apierr.New(apierr.Invalid, "context name must not be empty")
		}
		if _, taken := cfg.Contexts[newName]; taken && newName != oldName {
			return apierr.New(apierr.Invalid, "context %q already exists", newName)
		}
		delete(cfg.Contexts, oldName)
		cfg.Contexts[newName] = c
		if cfg.CurrentContext == oldName {
			cfg.CurrentContext = newName
		}
		listed = m.listingsOf(path, oldName)
		return nil
	}, func() {
		if newName != oldName {
			m.rebind(path, listed, oldName, newName)
		}
	})
	if err != nil || newName == oldName {
		return err
	}
	return m.followRename(listed, newName)
}

// listedContext is a loaded context about to be renamed.
type listedContext struct{ id, file string }

// listingsOf finds the loaded contexts called name in the file at path,
// however each was listed (a symlink and its target are one file).
func (m *Manager) listingsOf(path, name string) []listedContext {
	want, err := os.Stat(path)
	if err != nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []listedContext
	for id, e := range m.entries {
		if e.ctx.Name != name {
			continue
		}
		if st, err := os.Stat(e.ctx.File); err == nil && os.SameFile(want, st) {
			out = append(out, listedContext{id: id, file: absPath(e.ctx.File)})
		}
	}
	return out
}

// rebind moves the tag bindings of a renamed context to its new name,
// replacing any left over from an earlier context of that name.
func (m *Manager) rebind(path string, listed []listedContext, oldName, newName string) {
	files := map[string]bool{absPath(path): true}
	for _, l := range listed {
		files[l.file] = true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	moving := map[string]bool{}
	for _, t := range m.cfg.Clusters {
		if files[t.File] && t.Context == oldName {
			moving[t.File] = true
		}
	}
	for k, t := range m.cfg.Clusters {
		switch {
		case !moving[t.File]:
		case t.Context == newName:
			delete(m.cfg.Clusters, k)
		case t.Context == oldName:
			t.Context = newName
			m.cfg.Clusters[k] = t
		}
	}
}

// followRename repoints the hotbar at the renamed context's new ID, saves the
// config and reports the renamed clusters. It runs after the reload.
func (m *Manager) followRename(listed []listedContext, newName string) error {
	m.mu.Lock()
	var infos []Info
	for _, l := range listed {
		for _, id := range m.order {
			e := m.entries[id]
			if refOf(e.ctx) != (contextRef{l.file, newName}) {
				continue
			}
			if i := slices.Index(m.cfg.Hotbar, l.id); i >= 0 {
				hotbar := slices.Clone(m.cfg.Hotbar)
				hotbar[i] = id
				m.cfg.Hotbar = hotbar
			}
			infos = append(infos, m.infoLocked(e))
		}
	}
	err := m.cfg.Persist()
	m.mu.Unlock()
	m.send(infos...)
	if err != nil {
		return apierr.New(apierr.Internal, "context renamed, but saving its tags failed: %v", err)
	}
	return nil
}

// DeleteContext removes a context (not its cluster or user entries, which
// other contexts may share). A deleted current-context is cleared. Its tags
// stay bound to the file and name, so they return if the context does.
func (m *Manager) DeleteContext(path, name string) error {
	return m.editKubeconfig(path, func(cfg *clientcmdapi.Config) error {
		if _, err := contextIn(cfg, path, name); err != nil {
			return err
		}
		delete(cfg.Contexts, name)
		if cfg.CurrentContext == name {
			cfg.CurrentContext = ""
		}
		return nil
	}, nil)
}

// SetContextNamespace sets a context's default namespace ("" clears it).
func (m *Manager) SetContextNamespace(path, name, namespace string) error {
	return m.editKubeconfig(path, func(cfg *clientcmdapi.Config) error {
		c, err := contextIn(cfg, path, name)
		if err != nil {
			return err
		}
		c.Namespace = strings.TrimSpace(namespace)
		return nil
	}, nil)
}

// WriteFileAtomic writes data to a temp file in path's directory with mode
// 0600, syncs it and renames it over path.
func WriteFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		return fail(err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}
