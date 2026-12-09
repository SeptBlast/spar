package core

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

// Defaults and bounds of the tunable settings.
const (
	DefaultInformerGraceSeconds = 60
	DefaultLogBufferLines       = 100_000
	DefaultMetricsPollSeconds   = 30

	minGraceSeconds = 10
	maxGraceSeconds = 3600
	minLogLines     = 1_000
	maxLogLines     = 1_000_000
	minPollSeconds  = 5
	maxPollSeconds  = 600
)

// Settings is the user configuration edited in the Settings dialog. The
// theme is a UI preference kept with the workspace, not here.
type Settings struct {
	// KubeconfigSources are files or folders; empty means DefaultSources.
	KubeconfigSources []string `json:"kubeconfigSources"`
	// DefaultSources is read-only: what an empty KubeconfigSources uses.
	DefaultSources       []string                      `json:"defaultSources"`
	Clusters             map[string]config.ClusterTags `json:"clusters"`
	Hotbar               []string                      `json:"hotbar"`
	InformerGraceSeconds int                           `json:"informerGraceSeconds"`
	LogBufferLines       int                           `json:"logBufferLines"`
	MetricsPollSeconds   int                           `json:"metricsPollSeconds"`
}

func orDefault(v, d int) int {
	if v == 0 {
		return d
	}
	return v
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// GetSettings returns the current settings with defaults filled in.
func (c *Core) GetSettings(_ context.Context) (Settings, error) {
	cfg := c.clusters.Config()
	clusters := cfg.Clusters
	if clusters == nil {
		clusters = map[string]config.ClusterTags{}
	}
	return Settings{
		KubeconfigSources:    nonNil(cfg.Kubeconfigs),
		DefaultSources:       nonNil(cluster.DefaultSources()),
		Clusters:             clusters,
		Hotbar:               nonNil(cfg.Hotbar),
		InformerGraceSeconds: orDefault(cfg.InformerGraceSeconds, DefaultInformerGraceSeconds),
		LogBufferLines:       orDefault(cfg.LogBufferLines, DefaultLogBufferLines),
		MetricsPollSeconds:   orDefault(cfg.MetricsPollSeconds, DefaultMetricsPollSeconds),
	}, nil
}

// SaveSettings validates s, writes config.yaml atomically and applies it
// live: changed kubeconfig sources reload the cluster list (and the file
// watcher), the informer grace applies to informers released from now on,
// and tag changes are pushed as cluster-state events. Nothing reconnects.
func (c *Core) SaveSettings(_ context.Context, s Settings) error {
	c.saveMu.Lock()
	defer c.saveMu.Unlock()
	sources, err := validSources(s.KubeconfigSources)
	if err != nil {
		return err
	}
	for _, b := range []struct {
		name        string
		v, min, max int
	}{
		{"informer grace (seconds)", s.InformerGraceSeconds, minGraceSeconds, maxGraceSeconds},
		{"log buffer (lines)", s.LogBufferLines, minLogLines, maxLogLines},
		{"metrics poll (seconds)", s.MetricsPollSeconds, minPollSeconds, maxPollSeconds},
	} {
		if b.v < b.min || b.v > b.max {
			return apierr.New(apierr.Invalid, "%s must be between %d and %d", b.name, b.min, b.max)
		}
	}

	prev := c.clusters.Config()
	next := prev.Clone()
	next.Kubeconfigs = sources
	next.Clusters = s.Clusters
	next.Hotbar = dedupe(s.Hotbar)
	next.InformerGraceSeconds = s.InformerGraceSeconds
	next.LogBufferLines = s.LogBufferLines
	next.MetricsPollSeconds = s.MetricsPollSeconds
	if err := c.clusters.UpdateConfig(next, func(cfg *config.Config) error { return cfg.Save(c.dir) }); err != nil {
		return apierr.As(err)
	}

	c.cache.SetGrace(time.Duration(s.InformerGraceSeconds) * time.Second)
	if !slices.Equal(prev.Kubeconfigs, sources) {
		c.clusters.SetSources(EffectiveSources(sources))
	}
	// Tags may have changed: refresh every cluster in the UI.
	for _, info := range c.clusters.List() {
		c.emit(event.Event{Type: "cluster-state", Cluster: &info})
	}
	return nil
}

// EffectiveSources is sources, or the defaults when none are configured.
func EffectiveSources(sources []string) []string {
	if len(sources) == 0 {
		return cluster.DefaultSources()
	}
	return sources
}

// validSources trims, expands a leading "~/" and requires absolute paths.
func validSources(in []string) ([]string, error) {
	out := []string{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			return nil, apierr.New(apierr.Invalid, "kubeconfig source must not be empty")
		}
		if rest, ok := strings.CutPrefix(s, "~/"); ok {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, apierr.New(apierr.Internal, "resolve home directory: %v", err)
			}
			s = filepath.Join(home, rest)
		}
		if !filepath.IsAbs(s) {
			return nil, apierr.New(apierr.Invalid, "kubeconfig source %q must be an absolute path", s)
		}
		s = filepath.Clean(s)
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out, nil
}

func dedupe(ids []string) []string {
	out := []string{}
	for _, id := range ids {
		if id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// ListKubeconfigFiles lists the files under the configured sources.
func (c *Core) ListKubeconfigFiles(_ context.Context) ([]string, error) {
	return nonNil(c.clusters.KubeconfigFiles()), nil
}

// ReadKubeconfig returns a configured kubeconfig file's content; paths
// outside the sources are forbidden.
func (c *Core) ReadKubeconfig(_ context.Context, path string) (string, error) {
	s, err := c.clusters.ReadKubeconfig(path)
	return s, wrap(err)
}

// WriteKubeconfig validates and writes a configured kubeconfig file,
// keeping a .bak copy. Every attempt is audited.
func (c *Core) WriteKubeconfig(_ context.Context, path, content string) error {
	return c.kubeconfigWrite(path, "", func() error { return c.clusters.WriteKubeconfig(path, content) })
}

// RenameContext renames a context in a configured kubeconfig file.
func (c *Core) RenameContext(_ context.Context, path, oldName, newName string) error {
	return c.kubeconfigWrite(path, "rename:"+oldName+"->"+newName, func() error { return c.clusters.RenameContext(path, oldName, newName) })
}

// DeleteContext removes a context from a configured kubeconfig file.
func (c *Core) DeleteContext(_ context.Context, path, name string) error {
	return c.kubeconfigWrite(path, "delete:"+name, func() error { return c.clusters.DeleteContext(path, name) })
}

// SetContextNamespace sets a context's default namespace.
func (c *Core) SetContextNamespace(_ context.Context, path, name, namespace string) error {
	return c.kubeconfigWrite(path, "namespace:"+name+"="+namespace, func() error { return c.clusters.SetContextNamespace(path, name, namespace) })
}

// kubeconfigWrite runs write and records it with verb kubeconfig-write,
// refused attempts included. The name is the file path, plus "#<change>"
// for a context edit so the audit log says which context changed.
func (c *Core) kubeconfigWrite(path, change string, write func() error) (err error) {
	name := path
	if change != "" {
		name += "#" + change
	}
	defer func() {
		c.record("kubeconfig-write", stream.ObjectRef{GVR: resources.GVR{Resource: "kubeconfig"}, Name: name}, err)
	}()
	return wrap(write())
}
