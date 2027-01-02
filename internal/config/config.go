// Package config loads and saves Spar's user configuration (~/.spar/config.yaml).
//
// The file carries a schema version (see Version): older files are migrated on
// Load, and a file from a newer Spar is read but never rewritten. Save
// regenerates the file, so comments are lost. Unknown top-level keys are kept;
// unknown keys inside a cluster entry are dropped. Load warns about both.
package config

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/SeptBlast/spar/internal/apierr"
)

const fileName = "config.yaml"

// ClusterTags are per-cluster guard flags enforced by later layers.
type ClusterTags struct {
	Production bool `json:"production"`
	ReadOnly   bool `json:"readOnly"`
	// NodeShell allows privileged node shells on this cluster.
	NodeShell bool `json:"nodeShell,omitempty"`
	// Color overrides the cluster's derived avatar colour (any CSS colour).
	Color string `json:"color,omitempty"`
	// Costs, when set, prices this cluster instead of Config.Costs, entirely.
	// Compare tags with Equal: == compares the Metrics and Costs pointers.
	Costs *Costs `json:"costs,omitempty"`
	// AIPolicy is off, local-only or any; see EffectiveAIPolicy.
	AIPolicy string `json:"aiPolicy,omitempty"`
	// File and Context bind a stored entry to one kubeconfig context: the
	// absolute kubeconfig path and the context name in it. The cluster ID
	// keying Config.Clusters depends on load order, so tags apply only where
	// the binding matches. An entry without a binding (hand written or from
	// an older version) is bound to whichever context has its ID on load.
	// cluster.Manager owns both fields.
	File    string `json:"file,omitempty"`
	Context string `json:"context,omitempty"`
	// Metrics configures the cluster's Prometheus source; nil means detect it.
	Metrics *MetricsSource `json:"metrics,omitempty"`
}

// MetricsSource says where a cluster's Prometheus or Mimir API is. It holds no
// secret: the password or token of a direct URL is kept in the Keychain.
type MetricsSource struct {
	Mode      string `json:"mode,omitempty"`      // auto (default) | service | url | off
	Namespace string `json:"namespace,omitempty"` // service mode
	Service   string `json:"service,omitempty"`
	Port      string `json:"port,omitempty"`   // name or number
	Scheme    string `json:"scheme,omitempty"` // http (default) | https
	// PathPrefix is put before /api/v1 in service mode.
	PathPrefix string `json:"pathPrefix,omitempty"`
	URL        string `json:"url,omitempty"`    // url mode
	Tenant     string `json:"tenant,omitempty"` // X-Scope-OrgID
	Auth       string `json:"auth,omitempty"`   // none | basic | bearer (url mode)
	Username   string `json:"username,omitempty"`
	CAFile     string `json:"caFile,omitempty"`
}

// MetricsSource returns the metrics settings of t: the zero value, detection,
// when none are set.
func (t ClusterTags) MetricsSource() MetricsSource {
	if t.Metrics == nil {
		return MetricsSource{}
	}
	return *t.Metrics
}

// Unbound returns t without its binding: the tags alone, sharing nothing
// with t.
func (t ClusterTags) Unbound() ClusterTags {
	t.File, t.Context = "", ""
	t.Metrics, t.Costs = t.Metrics.clone(), t.Costs.Clone()
	return t
}

// Equal reports whether t and o hold the same settings; the metrics source and
// the prices are compared by value.
func (t ClusterTags) Equal(o ClusterTags) bool {
	same := t.Costs.Equal(o.Costs) && (t.Metrics == nil) == (o.Metrics == nil) && t.MetricsSource() == o.MetricsSource()
	t.Costs, o.Costs, t.Metrics, o.Metrics = nil, nil, nil, nil
	return same && t == o
}

func (m *MetricsSource) clone() *MetricsSource {
	if m == nil {
		return nil
	}
	out := *m
	return &out
}

// Clone returns a copy that shares nothing with c; nil stays nil.
func (c *Costs) Clone() *Costs {
	if c == nil {
		return nil
	}
	out := *c
	out.GPUHour = maps.Clone(c.GPUHour)
	return &out
}

// Equal reports whether c and o hold the same prices; nil only equals nil.
func (c *Costs) Equal(o *Costs) bool {
	if c == nil || o == nil {
		return c == o
	}
	return c.Currency == o.Currency && c.CPUCoreHour == o.CPUCoreHour && c.MemoryGiBHour == o.MemoryGiBHour &&
		maps.Equal(c.GPUHour, o.GPUHour)
}

// Costs are the request prices per hour of the Cost view.
type Costs struct {
	Currency      string  `json:"currency,omitempty"` // default USD
	CPUCoreHour   float64 `json:"cpuCoreHour,omitempty"`
	MemoryGiBHour float64 `json:"memoryGiBHour,omitempty"`
	// GPUHour is keyed by product (H100), family (Hopper) or "default".
	GPUHour map[string]float64 `json:"gpuHour,omitempty"`
}

// MaxPrice bounds a price per hour, so that no total reaches infinity.
const MaxPrice = 1e6

// Validate refuses prices outside 0..MaxPrice, blank GPU keys and GPU keys
// that differ only by case.
func (c Costs) Validate() error {
	check := func(name string, v float64) error {
		if math.IsNaN(v) || v < 0 || v > MaxPrice {
			return apierr.New(apierr.Invalid, "the %s price must be between 0 and %d", name, int(MaxPrice))
		}
		return nil
	}
	if err := check("CPU", c.CPUCoreHour); err != nil {
		return err
	}
	if err := check("memory", c.MemoryGiBHour); err != nil {
		return err
	}
	seen := map[string]string{}
	for _, key := range slices.Sorted(maps.Keys(c.GPUHour)) {
		if strings.TrimSpace(key) == "" {
			return apierr.New(apierr.Invalid, "a GPU price needs a product, family or \"default\"")
		}
		if other, ok := seen[strings.ToLower(key)]; ok {
			return apierr.New(apierr.Invalid, "GPU prices %s and %s name the same GPU", other, key)
		}
		seen[strings.ToLower(key)] = key
		if err := check("GPU "+key, c.GPUHour[key]); err != nil {
			return err
		}
	}
	return nil
}

// Config is the on-disk user configuration.
type Config struct {
	// Version is the schema version; Save always writes the current one.
	Version     int      `json:"version"`
	Kubeconfigs []string `json:"kubeconfigs"`
	// CloudKubeconfigs adds Spar's own folder of cloud-discovered contexts
	// to the sources, whatever Kubeconfigs says (including the defaults an
	// empty list stands for).
	CloudKubeconfigs bool                   `json:"cloudKubeconfigs,omitempty"`
	Clusters         map[string]ClusterTags `json:"clusters"`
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
	// DebugImage and NodeShellImage are the images of debug containers and
	// node shell pods; empty means the default.
	DebugImage     string `json:"debugImage,omitempty"`
	NodeShellImage string `json:"nodeShellImage,omitempty"`
	// Costs prices the Cost view; nil when no price is set.
	Costs *Costs `json:"costs,omitempty"`
	// AI configures the model providers; AI is off until there is one.
	AI AI `json:"ai,omitzero"`

	// dir is where Load read the config from; see Persist.
	dir string
	// newer is the file's version when this build does not support it.
	newer int
	// warnings is what Load found odd about the file.
	warnings []string
	// unknown holds the top-level keys Spar does not know, for Save.
	unknown map[string]any
}

// Clone returns a copy that shares no slices or maps with c.
func (c *Config) Clone() *Config {
	out := *c
	out.Kubeconfigs = append([]string(nil), c.Kubeconfigs...)
	out.Hotbar = append([]string(nil), c.Hotbar...)
	out.Costs = c.Costs.Clone()
	out.AI = c.AI.Clone()
	if c.Clusters != nil {
		out.Clusters = make(map[string]ClusterTags, len(c.Clusters))
		for k, v := range c.Clusters {
			v.Costs = v.Costs.Clone()
			v.Metrics = v.Metrics.clone()
			out.Clusters[k] = v
		}
	}
	return &out
}

// Dir returns $SPAR_HOME or ~/.spar, creating it with mode 0700 or
// tightening an existing directory to it.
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
	// MkdirAll leaves the mode of an existing directory alone.
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // a directory needs the execute bit; 0700 is owner-only
		return "", apierr.New(apierr.Internal, "restrict config dir: %v", err)
	}
	return dir, nil
}

// Path is the config file of dir.
func Path(dir string) string { return filepath.Join(dir, fileName) }

// Load reads config.yaml from dir. A missing file yields an empty Config.
func Load(dir string) (*Config, error) {
	b, err := os.ReadFile(Path(dir))
	if errors.Is(err, os.ErrNotExist) {
		return &Config{Version: Version, dir: dir}, nil
	}
	if err != nil {
		return nil, apierr.New(apierr.Internal, "read config: %v", err)
	}
	c := &Config{dir: dir}
	if err := c.decode(b); err != nil {
		return nil, err
	}
	c.normaliseBindings()
	return c, nil
}

// normaliseBindings makes every bound file path absolute and clean, the form
// bindings are compared in. A path written otherwise never matched, so where
// another entry already names the same context in that form, this one goes,
// with a warning.
func (c *Config) normaliseBindings() {
	type binding struct{ file, context string }
	exact := make(map[binding]bool, len(c.Clusters))
	rewritten := map[string]ClusterTags{}
	for k, t := range c.Clusters {
		if t.File == "" || t.Context == "" {
			continue
		}
		file, err := filepath.Abs(t.File)
		switch {
		case err != nil:
		case file == t.File:
			exact[binding{t.File, t.Context}] = true
		default:
			t.File = file
			rewritten[k] = t
		}
	}
	for _, k := range slices.Sorted(maps.Keys(rewritten)) {
		t := rewritten[k]
		if exact[binding{t.File, t.Context}] {
			c.warnings = append(c.warnings, fmt.Sprintf("clusters.%q duplicates the entry for context %q in %s and is ignored; it is removed on the next save", k, t.Context, t.File))
			delete(c.Clusters, k)
		} else {
			c.Clusters[k] = t
		}
	}
}

// Save writes config.yaml into dir atomically with mode 0600. It refuses when
// the loaded file came from a newer Spar (see Writable); every write of
// config.yaml goes through here.
func (c *Config) Save(dir string) error {
	if err := c.Writable(); err != nil {
		return err
	}
	b, err := c.encode()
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
	if err := os.Rename(name, Path(dir)); err != nil {
		_ = os.Remove(name)
		return apierr.New(apierr.Internal, "write config: %v", err)
	}
	return nil
}

// Persist saves c back to the directory Load read it from. A Config that did
// not come from Load has none, and Persist does nothing.
func (c *Config) Persist() error {
	if c.dir == "" {
		return nil
	}
	return c.Save(c.dir)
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
