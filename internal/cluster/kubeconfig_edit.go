package cluster

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/SeptBlast/spar/internal/apierr"
)

// backupSuffix is appended to a kubeconfig's path for the copy kept before
// each in-app write. Folder sources skip files with this suffix.
const backupSuffix = ".bak"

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

// allowedPath returns the cleaned path when it names one of
// KubeconfigFiles, else a forbidden error. Only files Spar already lists
// can be read or written: a path outside the sources, or a new file, is
// refused.
func (m *Manager) allowedPath(path string) (string, error) {
	if path == "" || !filepath.IsAbs(path) {
		return "", apierr.New(apierr.Forbidden, "%q is not a configured kubeconfig file", path)
	}
	clean := filepath.Clean(path)
	if !slices.Contains(m.KubeconfigFiles(), clean) {
		return "", apierr.New(apierr.Forbidden, "%q is not under a configured kubeconfig source", path)
	}
	return clean, nil
}

// ReadKubeconfig returns the content of a configured kubeconfig file.
func (m *Manager) ReadKubeconfig(path string) (string, error) {
	p, err := m.allowedPath(path)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", apierr.New(apierr.Internal, "read %s: %v", p, err)
	}
	return string(b), nil
}

// WriteKubeconfig validates content as a kubeconfig, keeps the current file
// as <path>.bak (mode 0600), then writes content atomically with mode 0600
// and reloads the contexts. Invalid content returns invalid with the parse
// error and leaves both files untouched. Writes go to the symlink target
// when path is a symlink, so the link survives.
func (m *Manager) WriteKubeconfig(path, content string) error {
	p, err := m.allowedPath(path)
	if err != nil {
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
	return m.writeValidated(p, []byte(content))
}

func (m *Manager) writeValidated(p string, content []byte) error {
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return apierr.New(apierr.Internal, "resolve %s: %v", p, err)
	}
	prev, err := os.ReadFile(real)
	if err != nil {
		return apierr.New(apierr.Internal, "read %s: %v", p, err)
	}
	if err := writeFileAtomic(real+backupSuffix, prev); err != nil {
		return apierr.New(apierr.Internal, "write backup %s: %v", real+backupSuffix, err)
	}
	if err := writeFileAtomic(real, content); err != nil {
		return apierr.New(apierr.Internal, "write %s: %v", p, err)
	}
	m.Reload()
	return nil
}

// editKubeconfig loads path, applies edit and writes the result through the
// same backed-up path as WriteKubeconfig.
func (m *Manager) editKubeconfig(path string, edit func(*clientcmdapi.Config) error) error {
	p, err := m.allowedPath(path)
	if err != nil {
		return err
	}
	m.editMu.Lock()
	defer m.editMu.Unlock()
	b, err := os.ReadFile(p)
	if err != nil {
		return apierr.New(apierr.Internal, "read %s: %v", p, err)
	}
	cfg, err := clientcmd.Load(b)
	if err != nil {
		return apierr.New(apierr.Invalid, "invalid kubeconfig %s: %v", p, err)
	}
	if err := edit(cfg); err != nil {
		return err
	}
	out, err := clientcmd.Write(*cfg)
	if err != nil {
		return apierr.New(apierr.Internal, "encode kubeconfig: %v", err)
	}
	return m.writeValidated(p, out)
}

func contextIn(cfg *clientcmdapi.Config, path, name string) (*clientcmdapi.Context, error) {
	c, ok := cfg.Contexts[name]
	if !ok {
		return nil, apierr.New(apierr.NotFound, "context %q not found in %s", name, path)
	}
	return c, nil
}

// RenameContext renames a context in a configured kubeconfig file;
// current-context follows the rename. The new name must be free.
func (m *Manager) RenameContext(path, oldName, newName string) error {
	newName = strings.TrimSpace(newName)
	return m.editKubeconfig(path, func(cfg *clientcmdapi.Config) error {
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
		return nil
	})
}

// DeleteContext removes a context (not its cluster or user entries, which
// other contexts may share). A deleted current-context is cleared.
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
	})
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
	})
}

// writeFileAtomic writes data to a temp file in path's directory with mode
// 0600, syncs it and renames it over path.
func writeFileAtomic(path string, data []byte) error {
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
