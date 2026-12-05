// Package config loads and saves Spar's user configuration (~/.spar/config.yaml).
package config

import (
	"errors"
	"os"
	"path/filepath"

	"sigs.k8s.io/yaml"

	"github.com/SeptBlast/spar/internal/apierr"
)

const fileName = "config.yaml"

// ClusterTags are per-cluster guard flags enforced by later layers.
type ClusterTags struct {
	Production bool `json:"production"`
	ReadOnly   bool `json:"readOnly"`
	// Color overrides the cluster's derived avatar colour (any CSS colour).
	Color string `json:"color,omitempty"`
}

// Config is the on-disk user configuration.
type Config struct {
	Kubeconfigs []string               `json:"kubeconfigs"`
	Clusters    map[string]ClusterTags `json:"clusters"`
	// Hotbar is the pinned cluster IDs in display order. Entries for
	// clusters that no longer exist are kept and hidden by the UI.
	Hotbar []string `json:"hotbar,omitempty"`
	// InformerGraceSeconds is how long an unused informer keeps running;
	// zero means the default.
	InformerGraceSeconds int `json:"informerGraceSeconds,omitempty"`
	// LogBufferLines is how many lines a log tab keeps; zero means the default.
	LogBufferLines int `json:"logBufferLines,omitempty"`
	// MetricsPollSeconds is the metrics-server polling interval; zero means the default.
	MetricsPollSeconds int `json:"metricsPollSeconds,omitempty"`
}

// Clone returns a copy that shares no slices or maps with c.
func (c *Config) Clone() *Config {
	out := *c
	out.Kubeconfigs = append([]string(nil), c.Kubeconfigs...)
	out.Hotbar = append([]string(nil), c.Hotbar...)
	if c.Clusters != nil {
		out.Clusters = make(map[string]ClusterTags, len(c.Clusters))
		for k, v := range c.Clusters {
			out.Clusters[k] = v
		}
	}
	return &out
}

// Dir returns $SPAR_HOME or ~/.spar, creating it with mode 0700.
func Dir() (string, error) {
	dir := os.Getenv("SPAR_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", apierr.New(apierr.Internal, "resolve home directory: %v", err)
		}
		dir = filepath.Join(home, ".spar")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", apierr.New(apierr.Internal, "create config dir: %v", err)
	}
	return dir, nil
}

// Load reads config.yaml from dir. A missing file yields an empty Config.
func Load(dir string) (*Config, error) {
	b, err := os.ReadFile(filepath.Join(dir, fileName))
	if errors.Is(err, os.ErrNotExist) {
		return &Config{}, nil
	}
	if err != nil {
		return nil, apierr.New(apierr.Internal, "read config: %v", err)
	}
	c := &Config{}
	if err := yaml.Unmarshal(b, c); err != nil {
		return nil, apierr.New(apierr.Invalid, "malformed config: %v", err)
	}
	return c, nil
}

// Save writes config.yaml into dir atomically with mode 0600.
func (c *Config) Save(dir string) error {
	b, err := yaml.Marshal(c)
	if err != nil {
		return apierr.New(apierr.Internal, "encode config: %v", err)
	}
	tmp, err := os.CreateTemp(dir, fileName+".tmp-*")
	if err != nil {
		return apierr.New(apierr.Internal, "create temp config: %v", err)
	}
	name := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(name)
		return apierr.New(apierr.Internal, "write config: %v", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		return fail(err)
	}
	if _, err := tmp.Write(b); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return apierr.New(apierr.Internal, "write config: %v", err)
	}
	if err := os.Rename(name, filepath.Join(dir, fileName)); err != nil {
		_ = os.Remove(name)
		return apierr.New(apierr.Internal, "write config: %v", err)
	}
	return nil
}

// Tags returns the tags for a cluster; unknown IDs yield the zero value.
func (c *Config) Tags(clusterID string) ClusterTags {
	return c.Clusters[clusterID]
}

// SetTags records tags for a cluster, initialising the map if needed.
func (c *Config) SetTags(clusterID string, t ClusterTags) {
	if c.Clusters == nil {
		c.Clusters = map[string]ClusterTags{}
	}
	c.Clusters[clusterID] = t
}
