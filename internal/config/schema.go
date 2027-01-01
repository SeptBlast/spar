package config

import (
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/SeptBlast/spar/internal/apierr"
)

// Version is the config.yaml schema version this build reads and writes. A
// file without a version key is version 0.
const Version = 1

// rawMap is config.yaml before typed decoding.
type rawMap = map[string]any

// migrations[v] rewrites a version v file into version v+1. There is one for
// every version below Version; Load runs them in order.
var migrations = map[int]func(*rawMap) error{
	// v1 only added the version key.
	0: func(*rawMap) error { return nil },
}

// decode fills c from the content of config.yaml.
func (c *Config) decode(b []byte) error {
	var raw rawMap
	if err := yaml.Unmarshal(b, &raw); err != nil {
		return apierr.New(apierr.Invalid, "malformed config: %v", err)
	}
	version, err := versionOf(raw)
	if err != nil {
		return err
	}
	if version > Version {
		c.newer = version
		c.warnings = []string{c.newerMessage()}
		// Keep whatever this build understands: the decoder skips unknown
		// keys and carries on past a value whose type changed.
		if err := yaml.Unmarshal(b, c); err != nil {
			c.warnings = append(c.warnings, "parts of config.yaml cannot be read by this version of Spar; some settings, including cluster protection tags, may not be applied")
		}
		return nil
	}
	if version < Version {
		if b, err = c.migrate(b, raw, version); err != nil {
			return err
		}
	}
	if err := yaml.Unmarshal(b, c); err != nil {
		return apierr.New(apierr.Invalid, "malformed config: %v", err)
	}
	c.Version = Version
	c.checkKeys(raw)
	c.CheckPrices()
	c.checkAIPolicies()
	return nil
}

// migrate brings raw from version up to Version and returns the content to
// decode: b itself unless a migration changed something.
func (c *Config) migrate(b []byte, raw rawMap, version int) ([]byte, error) {
	var before rawMap
	if err := yaml.Unmarshal(b, &before); err != nil {
		return nil, apierr.New(apierr.Invalid, "malformed config: %v", err)
	}
	if raw == nil { // an empty file
		return b, nil
	}
	for v := version; v < Version; v++ {
		step := migrations[v]
		if step == nil {
			return nil, apierr.New(apierr.Internal, "no config migration from version %d", v)
		}
		if err := step(&raw); err != nil {
			return nil, apierr.New(apierr.Invalid, "migrate config from version %d: %v", v, err)
		}
	}
	if reflect.DeepEqual(before, raw) {
		return b, nil
	}
	out, err := yaml.Marshal(raw)
	if err != nil {
		return nil, apierr.New(apierr.Internal, "encode migrated config: %v", err)
	}
	c.warnings = append(c.warnings, fmt.Sprintf("config.yaml was migrated from version %d to %d; it is rewritten on the next save", version, Version))
	return out, nil
}

func versionOf(raw rawMap) (int, error) {
	for k, v := range raw {
		if !strings.EqualFold(k, "version") {
			continue
		}
		n, ok := v.(float64)
		if !ok || n < 0 || n > math.MaxInt32 || n != math.Trunc(n) {
			return 0, apierr.New(apierr.Invalid, "malformed config: version must be a whole number")
		}
		return int(n), nil
	}
	return 0, nil
}

// CheckPrices adds a warning for every block of prices the Cost view will
// refuse. Load runs it, and so must a rewrite that keeps such prices.
func (c *Config) CheckPrices() {
	c.checkCosts("costs", c.Costs)
	for _, id := range slices.Sorted(maps.Keys(c.Clusters)) {
		c.checkCosts("clusters."+id+".costs", c.Clusters[id].Costs)
	}
}

// checkCosts warns about prices the Cost view will refuse.
func (c *Config) checkCosts(path string, costs *Costs) {
	if costs == nil {
		return
	}
	if err := costs.Validate(); err != nil {
		c.warnings = append(c.warnings, fmt.Sprintf("%s: %s; the Cost view is unavailable until it is fixed", path, apierr.As(err).Message))
	}
}

// checkKeys warns about keys Spar does not know, and keeps the top-level ones
// for Save. Only key names are reported, never values.
func (c *Config) checkKeys(raw rawMap) {
	top := jsonKeys(reflect.TypeFor[Config]())
	entry := jsonKeys(reflect.TypeFor[ClusterTags]())
	source := jsonKeys(reflect.TypeFor[MetricsSource]())
	price := jsonKeys(reflect.TypeFor[Costs]())
	for _, k := range slices.Sorted(maps.Keys(raw)) {
		known, exact := matchKey(k, top)
		switch {
		case exact:
		case known != "":
			c.warnings = append(c.warnings, caseWarning(k, known))
		default:
			if c.unknown == nil {
				c.unknown = rawMap{}
			}
			c.unknown[k] = raw[k]
			c.warnings = append(c.warnings, fmt.Sprintf("unknown key %s%s; Spar ignores it and keeps it in the file", k, suggestion(k, top)))
		}
		if known == "costs" {
			block, _ := raw[k].(map[string]any)
			c.checkNestedKeys(k, block, price)
		}
		if known == "ai" {
			block, _ := raw[k].(map[string]any)
			c.checkAIKeys(k, block)
		}
		if known != "clusters" {
			continue
		}
		clusters, _ := raw[k].(map[string]any)
		for _, id := range slices.Sorted(maps.Keys(clusters)) {
			tags, _ := clusters[id].(map[string]any)
			c.checkNestedKeys("clusters."+id, tags, entry)
			for _, f := range slices.Sorted(maps.Keys(tags)) {
				block, _ := tags[f].(map[string]any)
				path := "clusters." + id + "." + f
				switch name, _ := matchKey(f, entry); name {
				case "metrics":
					c.checkNestedKeys(path, block, source)
				case "costs":
					c.checkNestedKeys(path, block, price)
				}
			}
		}
	}
}

// checkNestedKeys warns about the keys of an entry at path that Spar does not
// know and so drops on the next save: a misspelt price would otherwise read
// as 0.
func (c *Config) checkNestedKeys(path string, entry map[string]any, known []string) {
	for _, f := range slices.Sorted(maps.Keys(entry)) {
		switch name, exact := matchKey(f, known); {
		case exact:
		case name != "":
			c.warnings = append(c.warnings, caseWarning(path+"."+f, name))
		default:
			c.warnings = append(c.warnings, fmt.Sprintf("unknown key %s.%s%s; Spar ignores it and drops it the next time it saves", path, f, suggestion(f, known)))
		}
	}
}

// caseWarning is for a key that differs from a known one only in case: the
// decoder applies it, so it must not be reported as ignored.
func caseWarning(path, known string) string {
	return fmt.Sprintf("unknown key %s (did you mean %s?); it is read as %s and written that way on the next save", path, known, known)
}

// jsonKeys are the JSON names of t's exported fields.
func jsonKeys(t reflect.Type) []string {
	var out []string
	for f := range t.Fields() {
		if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); f.IsExported() && name != "" {
			out = append(out, name)
		}
	}
	return out
}

// matchKey returns the known name the decoder reads key as ("" if none) and
// whether key is spelled exactly that way.
func matchKey(key string, known []string) (name string, exact bool) {
	if slices.Contains(known, key) {
		return key, true
	}
	if i := slices.IndexFunc(known, func(k string) bool { return strings.EqualFold(k, key) }); i >= 0 {
		return known[i], false
	}
	return "", false
}

// suggestion is " (did you mean x?)" for the known name closest to key, or ""
// when none is within two edits.
func suggestion(key string, known []string) string {
	best, dist := "", 3
	for _, k := range known {
		if d := editDistance(strings.ToLower(key), strings.ToLower(k)); d < dist {
			best, dist = k, d
		}
	}
	if best == "" || dist >= len(key) {
		return ""
	}
	return " (did you mean " + best + "?)"
}

// editDistance is the Levenshtein distance between a and b, by byte.
func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		diag := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			diag, row[j] = row[j], min(row[j]+1, row[j-1]+1, diag+cost)
		}
	}
	return row[len(b)]
}

// Warnings lists what Load found odd about the file: a newer version,
// migrations applied and unknown keys.
func (c *Config) Warnings() []string { return slices.Clone(c.warnings) }

// DiscardWarnings drops the Load warnings, for when the file is rewritten.
func (c *Config) DiscardWarnings() { c.warnings = nil }

// Writable is nil unless config.yaml comes from a newer Spar, in which case
// Save refuses so nothing this build does not understand is lost.
func (c *Config) Writable() error {
	if c.newer == 0 {
		return nil
	}
	return apierr.New(apierr.Invalid, "%s", c.newerMessage())
}

func (c *Config) newerMessage() string {
	return fmt.Sprintf("config.yaml was written by a newer Spar (v%d); settings changes are disabled to avoid data loss", c.newer)
}

// encode is the content Save writes: the current version, the known fields
// and the unknown top-level keys Load found.
func (c *Config) encode() ([]byte, error) {
	out := *c
	out.Version = Version
	b, err := yaml.Marshal(&out)
	if err != nil || len(c.unknown) == 0 {
		return b, err
	}
	extra, err := yaml.Marshal(c.unknown)
	// Two block mappings with disjoint keys concatenate into one.
	return append(b, extra...), err
}
