package config

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// The values of ClusterTags.AIPolicy.
const (
	AIPolicyOff       = "off"
	AIPolicyLocalOnly = "local-only"
	AIPolicyAny       = "any"
)

// The values of AI.Preview; empty means AIPreviewFirst.
const (
	AIPreviewAlways = "always"
	AIPreviewFirst  = "first"
	AIPreviewNever  = "never"
)

// AI is the ai block of config.yaml. It never holds an API key: those are in
// the macOS Keychain.
type AI struct {
	Providers []AIProvider `json:"providers,omitzero"`
	// Default names the provider used unless the user picks another.
	Default string `json:"default,omitempty"`
	Preview string `json:"preview,omitempty"` // always | first (default) | never
	// Redact are the user's own redaction patterns (Go RE2).
	Redact []string `json:"redact,omitempty"`
	// LogContent keeps the redacted requests and replies on disk.
	LogContent bool `json:"logContent,omitempty"`
}

// AIProvider is one configured model endpoint.
type AIProvider struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"` // anthropic | openaicompat
	BaseURL string `json:"baseURL,omitempty"`
	Model   string `json:"model"`
	// Local is the user's declaration that requests stay on their own
	// infrastructure; local-only clusters accept only such providers.
	Local           bool    `json:"local,omitempty"`
	ContextWindow   int     `json:"contextWindow,omitempty"`
	PriceInPerMTok  float64 `json:"priceInPerMTok,omitempty"`
	PriceOutPerMTok float64 `json:"priceOutPerMTok,omitempty"`
	// KeySaved says a key was stored in the Keychain; ToolUse is what the last
	// Test found. Spar sets both.
	KeySaved bool `json:"keySaved,omitempty"`
	ToolUse  bool `json:"toolUse,omitempty"`
}

// Provider returns the provider named name.
func (a AI) Provider(name string) (AIProvider, bool) {
	i := slices.IndexFunc(a.Providers, func(p AIProvider) bool { return p.Name == name })
	if i < 0 {
		return AIProvider{}, false
	}
	return a.Providers[i], true
}

// Clone returns a copy that shares no slices with a.
func (a AI) Clone() AI {
	a.Providers, a.Redact = slices.Clone(a.Providers), slices.Clone(a.Redact)
	return a
}

// Equal reports whether a and o hold the same settings.
func (a AI) Equal(o AI) bool {
	return a.Default == o.Default && a.Preview == o.Preview && a.LogContent == o.LogContent &&
		slices.Equal(a.Providers, o.Providers) && slices.Equal(a.Redact, o.Redact)
}

// EffectiveAIPolicy is the AI policy in force: off for a production cluster
// that sets none, any for another. A value Spar does not know is off.
func (t ClusterTags) EffectiveAIPolicy() string {
	switch t.AIPolicy {
	case AIPolicyOff, AIPolicyLocalOnly, AIPolicyAny:
		return t.AIPolicy
	case "":
		if !t.Production {
			return AIPolicyAny
		}
	}
	return AIPolicyOff
}

// AIStrictness orders effective policies: a higher one lets less leave.
func AIStrictness(policy string) int {
	switch policy {
	case AIPolicyAny:
		return 0
	case AIPolicyLocalOnly:
		return 1
	}
	return 2
}

// RestrictAI makes t's AI policy at least as strict as add's.
func (t *ClusterTags) RestrictAI(add ClusterTags) {
	if p := add.EffectiveAIPolicy(); AIStrictness(p) > AIStrictness(t.EffectiveAIPolicy()) {
		t.AIPolicy = p
	}
}

// checkAIPolicies warns about policies Spar reads as off.
func (c *Config) checkAIPolicies() {
	for _, id := range slices.Sorted(maps.Keys(c.Clusters)) {
		switch c.Clusters[id].AIPolicy {
		case "", AIPolicyOff, AIPolicyLocalOnly, AIPolicyAny:
		default:
			c.warnings = append(c.warnings, fmt.Sprintf("clusters.%s.aiPolicy: must be off, local-only or any; AI is off for this cluster until it is fixed", id))
		}
	}
}

// checkAIKeys warns about unknown keys of the ai block, and says where a key
// written into the file belongs. Only key names are reported, never values.
func (c *Config) checkAIKeys(path string, block map[string]any) {
	known := jsonKeys(reflect.TypeFor[AI]())
	provider := jsonKeys(reflect.TypeFor[AIProvider]())
	check := func(path string, entry map[string]any, known []string) {
		rest := map[string]any{}
		for _, k := range slices.Sorted(maps.Keys(entry)) {
			name, _ := matchKey(k, known)
			l := strings.ToLower(k)
			if name == "" && (strings.Contains(l, "key") || strings.Contains(l, "token") || strings.Contains(l, "secret")) {
				c.warnings = append(c.warnings, fmt.Sprintf("%s.%s: API keys are not read from config.yaml; save the key in Settings (AI). Spar removes it the next time it saves", path, k))
				continue
			}
			rest[k] = entry[k]
		}
		c.checkNestedKeys(path, rest, known)
	}
	check(path, block, known)
	for k, v := range block {
		list, _ := v.([]any)
		if name, _ := matchKey(k, known); name != "providers" {
			continue
		}
		for i, e := range list {
			entry, _ := e.(map[string]any)
			check(fmt.Sprintf("%s.providers[%d]", path, i), entry, provider)
		}
	}
}
