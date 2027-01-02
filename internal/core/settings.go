package core

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cloud"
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

	// defaultShellImage is the image of debug containers and node shells.
	defaultShellImage = "busybox"
	maxImageRef       = 512
)

// Settings is the user configuration edited in the Settings dialog. The
// theme is a UI preference kept with the workspace, not here.
type Settings struct {
	// ConfigPath is read-only: the config.yaml that is saved to.
	ConfigPath string `json:"configPath"`
	// KubeconfigSources are files or folders; empty means DefaultSources.
	KubeconfigSources []string `json:"kubeconfigSources"`
	// DefaultSources is read-only: what an empty KubeconfigSources uses.
	DefaultSources []string `json:"defaultSources"`
	// CloudKubeconfigs includes CloudKubeconfigDir (read-only), the clusters
	// added from cloud accounts, beside KubeconfigSources.
	CloudKubeconfigs     bool                          `json:"cloudKubeconfigs"`
	CloudKubeconfigDir   string                        `json:"cloudKubeconfigDir"`
	Clusters             map[string]config.ClusterTags `json:"clusters"`
	Hotbar               []string                      `json:"hotbar"`
	InformerGraceSeconds int                           `json:"informerGraceSeconds"`
	LogBufferLines       int                           `json:"logBufferLines"`
	MetricsPollSeconds   int                           `json:"metricsPollSeconds"`
	// DebugImage and NodeShellImage are the images of debug containers and
	// node shell pods; empty saves the default.
	DebugImage     string `json:"debugImage"`
	NodeShellImage string `json:"nodeShellImage"`
	// Costs are the Cost view's prices; an empty currency saves as USD.
	Costs config.Costs `json:"costs"`
	// AI are the model providers; keys are set with SetAIKey, and KeySaved and
	// ToolUse are read-only.
	AI config.AI `json:"ai"`
	// ConfigError is read-only: set when config.yaml could not be parsed and
	// defaults are in use.
	ConfigError string `json:"configError,omitempty"`
	// ConfigWarnings is read-only: what was odd about config.yaml when it was
	// loaded (a newer version, migrations applied, unknown keys).
	ConfigWarnings []string `json:"configWarnings,omitempty"`
}

func orDefault(v, d int) int {
	if v == 0 {
		return d
	}
	return v
}

func imageOrDefault(v string) string {
	if v == "" {
		return defaultShellImage
	}
	return v
}

// validImage refuses text that cannot be an image reference.
func validImage(s string) error {
	if len(s) > maxImageRef || strings.ContainsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }) {
		return apierr.New(apierr.Invalid, "not a container image reference")
	}
	return nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// GetSettings returns the current settings with defaults filled in. Clusters
// carry their bindings, which SaveSettings takes back: IDs can move meanwhile.
func (c *Core) GetSettings(_ context.Context) (Settings, error) {
	cfg := c.clusters.Config()
	clusters := c.clusters.BoundTags()
	if clusters == nil {
		clusters = map[string]config.ClusterTags{}
	}
	var configError string
	if p := c.configError.Load(); p != nil {
		configError = *p
	}
	return Settings{
		ConfigPath:           shortHome(config.Path(c.dir)),
		ConfigError:          configError,
		ConfigWarnings:       cfg.Warnings(),
		KubeconfigSources:    nonNil(cfg.Kubeconfigs),
		CloudKubeconfigs:     cfg.CloudKubeconfigs,
		CloudKubeconfigDir:   cloud.Dir(c.dir),
		DefaultSources:       nonNil(cluster.DefaultSources()),
		Clusters:             clusters,
		Hotbar:               nonNil(cfg.Hotbar),
		InformerGraceSeconds: orDefault(cfg.InformerGraceSeconds, DefaultInformerGraceSeconds),
		LogBufferLines:       orDefault(cfg.LogBufferLines, DefaultLogBufferLines),
		MetricsPollSeconds:   orDefault(cfg.MetricsPollSeconds, DefaultMetricsPollSeconds),
		DebugImage:           imageOrDefault(cfg.DebugImage),
		NodeShellImage:       imageOrDefault(cfg.NodeShellImage),
		Costs:                costsOf(cfg),
		AI:                   aiSettingsOf(cfg),
	}, nil
}

// SaveSettings validates s, writes config.yaml atomically and applies it
// live: changed kubeconfig sources reload the cluster list (and the file
// watcher), the informer grace applies to informers released from now on,
// and tag changes are pushed as cluster-state events. Nothing reconnects.
// Adding a source, clearing a readOnly or production tag, enabling a node
// shell or changing the node shell image needs the user's confirmation. Every attempt is audited.
//
// s.Clusters may be keyed by IDs that have moved since it was read: each entry
// is saved, compared and audited by the context it is bound to.
func (c *Core) SaveSettings(_ context.Context, s Settings) (err error) {
	c.saveMu.Lock()
	defer c.saveMu.Unlock()
	var detail string
	defer func() {
		e := auditEntry("save-settings", stream.ObjectRef{GVR: resources.GVR{Resource: "settings"}})
		e.Detail = detail
		c.recordEntry(e, err)
	}()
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

	for _, image := range []string{s.DebugImage, s.NodeShellImage} {
		if err := validImage(image); err != nil {
			return err
		}
	}

	prev := c.clusters.Config()
	// Save would refuse too; do not ask the user to confirm first.
	if err := prev.Writable(); err != nil {
		return err
	}
	stored, placed, err := c.clusters.PlaceTags(s.Clusters)
	if err != nil {
		return err
	}
	clusters := tagChanges(stored, placed)
	for _, t := range clusters {
		for _, check := range []func(prev, next config.ClusterTags) error{validMetricsChange, validAIPolicyChange} {
			if err := check(t.old, t.cur); err != nil {
				ae := apierr.As(err)
				return apierr.New(ae.Code, "cluster %q: %s", t.id, ae.Message)
			}
		}
	}
	// Only changed prices are validated: hand-edited bad ones, which Load
	// warns about, must not block other settings such as a guard.
	if old := costsOf(prev); !s.Costs.Equal(&old) {
		if err := s.Costs.Validate(); err != nil {
			return err
		}
	}
	for _, t := range clusters {
		if !t.cur.Costs.Equal(t.old.Costs) {
			if err := validClusterCosts(t.id, t.cur.Costs); err != nil {
				return err
			}
		}
	}
	// A caller that sends no providers sends no ai block: it changes none.
	nextAI := prev.AI
	if s.AI.Providers != nil {
		if nextAI, err = changedAI(prev.AI, s.AI); err != nil {
			return err
		}
	}
	next := prev.Clone()
	next.DiscardWarnings()
	next.AI = nextAI
	next.Kubeconfigs = asWritten(sources, prev.Kubeconfigs)
	next.CloudKubeconfigs = s.CloudKubeconfigs
	next.Clusters = placed
	next.Hotbar = dedupe(s.Hotbar)
	next.InformerGraceSeconds = s.InformerGraceSeconds
	next.LogBufferLines = s.LogBufferLines
	next.MetricsPollSeconds = s.MetricsPollSeconds
	next.DebugImage = storedImage(s.DebugImage)
	next.NodeShellImage = storedImage(s.NodeShellImage)
	next.Costs = storedCosts(s.Costs)
	// Unchanged bad prices are saved as they are: keep saying so.
	next.CheckPrices()
	changes := diffSettings(prev, sources, clusters)
	switch {
	case next.CloudKubeconfigs && !prev.CloudKubeconfigs:
		changes.added = append(changes.added, cloud.Dir(c.dir))
	case prev.CloudKubeconfigs && !next.CloudKubeconfigs:
		changes.removed = append(changes.removed, cloud.Dir(c.dir))
	}
	if old, cur := imageOrDefault(prev.DebugImage), imageOrDefault(next.DebugImage); old != cur {
		changes.debugImage = fmt.Sprintf("debug image %q->%q", old, cur)
	}
	if old, cur := imageOrDefault(prev.NodeShellImage), imageOrDefault(next.NodeShellImage); old != cur {
		changes.nodeShellImage = fmt.Sprintf("node shell image %q->%q", old, cur)
		// The new image first and whole: it is what the user approves.
		changes.nodeShellDialog = fmt.Sprintf("Change the image that runs privileged on nodes.\nNew image: %q\nPrevious: %s",
			cur, clip(fmt.Sprintf("%q", old), maxDetailLen))
	}
	changes.ai = aiChanges(prev.AI, next.AI)
	changes.aiConsent = aiConsent(prev.AI, next.AI)
	detail = changes.detail()
	if msg := changes.confirmation(); msg != "" {
		if err := c.confirm("Apply these settings?", msg); err != nil {
			return err
		}
	}
	if err := c.clusters.UpdateConfig(next, func(cfg *config.Config) error { return cfg.Save(c.dir) }); err != nil {
		return apierr.As(err)
	}
	c.configError.Store(nil)
	c.dropStaleAIKeys(prev.AI, next.AI)

	c.cache.SetGrace(time.Duration(s.InformerGraceSeconds) * time.Second)
	if !slices.Equal(prev.Kubeconfigs, next.Kubeconfigs) || prev.CloudKubeconfigs != next.CloudKubeconfigs {
		c.clusters.SetSources(configSources(next, c.dir))
	}
	// Tags may have changed: refresh every cluster in the UI.
	for _, info := range c.clusters.List() {
		c.closeReadOnlyShells(info.ID)
		c.emit(event.Event{Type: "cluster-state", Cluster: &info})
	}
	return nil
}

// storedImage is how config.yaml keeps an image: the default is not written.
func storedImage(s string) string {
	if s == defaultShellImage {
		return ""
	}
	return s
}

// settingsChanges is what a save changes that is confirmed or audited.
type settingsChanges struct {
	added, removed []string // kubeconfig sources
	tags, cleared  []string // one line per cluster; cleared removes a guard
	shells         []string // clusters that get node shells enabled

	debugImage, nodeShellImage string // "" when unchanged
	nodeShellDialog            string
	ai                         []string // provider and AI setting changes
	aiConsent                  string   // "" when nothing of it needs approval
}

// tagPair is one context's tags before and after a save, under the cluster ID
// (or key) it has after it.
type tagPair struct {
	id       string
	old, cur config.ClusterTags
}

// tagBinding names the context a stored entry is for; an entry without a
// binding is known by its key.
type tagBinding struct{ file, context, key string }

func bindingOf(key string, t config.ClusterTags) tagBinding {
	if t.Context == "" {
		return tagBinding{key: key}
	}
	return tagBinding{file: t.File, context: t.Context}
}

// tagChanges pairs the entries of stored and placed, each with one per
// context, by context and in the order of their IDs, leaving the bindings out.
func tagChanges(stored, placed map[string]config.ClusterTags) []tagPair {
	before := make(map[tagBinding]tagPair, len(stored))
	for k, t := range stored {
		before[bindingOf(k, t)] = tagPair{id: k, old: t.Unbound()}
	}
	out := make([]tagPair, 0, len(placed))
	for k, t := range placed {
		b := bindingOf(k, t)
		out = append(out, tagPair{k, before[b].old, t.Unbound()})
		delete(before, b)
	}
	out = slices.AppendSeq(out, maps.Values(before))
	slices.SortFunc(out, func(a, b tagPair) int { return strings.Compare(a.id, b.id) })
	return out
}

func diffSettings(prev *config.Config, sources []string, clusters []tagPair) settingsChanges {
	// Sources already in effect, including the defaults, are not "added".
	var had []string
	for _, s := range EffectiveSources(prev.Kubeconfigs) {
		if v, err := validSources([]string{s}); err == nil {
			had = append(had, v...)
		}
	}
	var d settingsChanges
	for _, s := range sources {
		if !slices.Contains(had, s) {
			d.added = append(d.added, s)
		}
	}
	if len(prev.Kubeconfigs) > 0 {
		for _, s := range had {
			if !slices.Contains(sources, s) {
				d.removed = append(d.removed, s)
			}
		}
	}
	for _, t := range clusters {
		id, old, cur := t.id, t.old, t.cur
		if old.Equal(cur) {
			continue
		}
		line := fmt.Sprintf("cluster %q: %s", id, tagChange(old, cur))
		d.tags = append(d.tags, line)
		if clearsGuard(old, cur) {
			d.cleared = append(d.cleared, line)
		}
		if enablesNodeShell(old, cur) {
			d.shells = append(d.shells, line)
		}
	}
	return d
}

func (d settingsChanges) detail() string {
	var parts []string
	if len(d.added) > 0 {
		parts = append(parts, fmt.Sprintf("sources added %q", d.added))
	}
	if len(d.removed) > 0 {
		parts = append(parts, fmt.Sprintf("sources removed %q", d.removed))
	}
	parts = append(parts, d.tags...)
	parts = append(parts, d.ai...)
	for _, image := range []string{d.debugImage, d.nodeShellImage} {
		if image != "" {
			parts = append(parts, image)
		}
	}
	return strings.Join(parts, "; ")
}

// confirmation is the dialog text, or "" when nothing needs approval.
func (d settingsChanges) confirmation() string {
	var parts []string
	if len(d.added) > 0 {
		parts = append(parts, "Add kubeconfig sources:\n"+strings.Join(d.added, "\n"))
	}
	if len(d.cleared) > 0 {
		parts = append(parts, "Remove cluster protection:\n"+strings.Join(d.cleared, "\n"))
	}
	if len(d.shells) > 0 {
		parts = append(parts, "Enable privileged node shells:\n"+strings.Join(d.shells, "\n")+"\n"+nodeShellWarning)
	}
	if d.aiConsent != "" {
		parts = append(parts, d.aiConsent)
	}
	if d.nodeShellDialog != "" {
		// Before the lists, which may be long.
		parts = append([]string{d.nodeShellDialog}, parts...)
	}
	return strings.Join(parts, "\n\n")
}

// EffectiveSources is sources with a leading "~" expanded, or the defaults
// when none are configured. config.yaml keeps the text as written; environment
// variables are not expanded.
func EffectiveSources(sources []string) []string {
	if len(sources) == 0 {
		return cluster.DefaultSources()
	}
	out := make([]string, len(sources))
	for i, s := range sources {
		out[i] = expandHome(s)
	}
	return out
}

// configSources is every source cfg puts in effect: EffectiveSources of its
// list, plus the cloud folder under home when it is switched on.
func configSources(cfg *config.Config, home string) []string {
	out := EffectiveSources(cfg.Kubeconfigs)
	if dir := cloud.Dir(home); cfg.CloudKubeconfigs && !slices.ContainsFunc(out, func(s string) bool { return filepath.Clean(s) == dir }) {
		out = append(slices.Clip(out), dir)
	}
	return out
}

// expandHome replaces a leading "~" or "~/" with the user's home directory.
// s is returned unchanged if it has neither or the home directory is unknown.
func expandHome(s string) string {
	rest, ok := strings.CutPrefix(s, "~")
	if !ok || rest != "" && rest[0] != '/' {
		return s
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return s
	}
	return filepath.Join(home, rest)
}

// shortHome makes path absolute and writes the user's home directory as "~".
func shortHome(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if rel, err := filepath.Rel(home, path); err == nil && filepath.IsLocal(rel) {
		return filepath.Join("~", rel)
	}
	return path
}

// asWritten replaces each of the validated sources that prev already names
// with prev's spelling, so saving does not rewrite an unchanged entry.
func asWritten(sources, prev []string) []string {
	out := slices.Clone(sources)
	for i, s := range out {
		if j := slices.IndexFunc(prev, func(p string) bool {
			return filepath.Clean(expandHome(strings.TrimSpace(p))) == s
		}); j >= 0 {
			out[i] = prev[j]
		}
	}
	return out
}

// validSources trims, expands a leading "~" and requires absolute paths.
func validSources(in []string) ([]string, error) {
	out := []string{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			return nil, apierr.New(apierr.Invalid, "kubeconfig source must not be empty")
		}
		s = expandHome(s)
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
// keeping a .bak copy. Adding or changing an exec or auth-provider user needs
// the user's confirmation, as does removing or renaming a guarded context or
// adding a route to a guarded server (the guards are then copied; see
// confirmGuardLoss). Every attempt is audited.
//
// RenameContext, DeleteContext and SetContextNamespace never alter users.
func (c *Core) WriteKubeconfig(_ context.Context, path, content string) error {
	return c.kubeconfigWrite(path, "", func() error {
		if err := c.confirmCredentialPlugins(path, content); err != nil {
			return err
		}
		// Tags must not change between comparing and copying them.
		c.saveMu.Lock()
		defer c.saveMu.Unlock()
		carry, err := c.confirmGuardLoss(path, content)
		if err != nil {
			return err
		}
		if err := c.bindGuards(path, carry); err != nil {
			return err
		}
		if err := c.clusters.WriteKubeconfig(path, content); err != nil {
			return err
		}
		for _, info := range c.clusters.List() {
			c.closeReadOnlyShells(info.ID)
		}
		return nil
	})
}

// RenameContext renames a context in a configured kubeconfig file.
func (c *Core) RenameContext(_ context.Context, path, oldName, newName string) error {
	return c.kubeconfigWrite(path, "rename:"+oldName+"->"+newName, func() error {
		// The context's tags move with it and could not be saved.
		if err := c.clusters.Config().Writable(); err != nil {
			return err
		}
		if err := c.clusters.RenameContext(path, oldName, newName); err != nil {
			return err
		}
		// Saved forwards are bound by context name, like the tags.
		newName := strings.TrimSpace(newName)
		if newName == oldName {
			return nil
		}
		if err := c.savedForwards.Rename(func(file string) bool { return sameFile(file, path) }, oldName, newName); err != nil {
			return apierr.New(apierr.Internal, "context renamed, but its saved forwards were not: %v", err)
		}
		return nil
	})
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
	if err := write(); err != nil {
		ae := apierr.As(err)
		if ae.Code == apierr.Invalid && strings.HasPrefix(ae.Message, "invalid kubeconfig") {
			return apierr.New(apierr.Invalid, "%s", firstLine(ae.Message))
		}
		return ae
	}
	return nil
}
