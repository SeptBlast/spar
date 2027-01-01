package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/SeptBlast/spar/internal/ai"
	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/metrics"
)

// testAITimeout bounds TestAIProvider, within the 30 s of a bound call.
const testAITimeout = 25 * time.Second

// AIProviderStatus is what TestAIProvider found about a provider.
type AIProviderStatus struct {
	Name     string `json:"name"`
	KeySaved bool   `json:"keySaved"`
	ToolUse  bool   `json:"toolUse"`
	Problem  string `json:"problem,omitempty"`
}

var errNoAIProvider = apierr.New(apierr.NotFound, "no AI provider with that name; save the settings first")

// SetAIKey saves a provider's API key in the Keychain, or deletes it when key
// is empty, if the provider's URL still has the origin the caller saw (else
// Conflict). It changes only local state. The audit log never has the value.
func (c *Core) SetAIKey(_ context.Context, provider, key, origin string) (err error) {
	// saveMu: the URL the key is bound to must not change under it.
	c.saveMu.Lock()
	defer c.saveMu.Unlock()
	value, invalid := cleanSecret(key)
	settings := c.clusters.Config().AI
	i := slices.IndexFunc(settings.Providers, func(p config.AIProvider) bool { return p.Name == provider })
	e := audit.Entry{Verb: "set-ai-key", Resource: "ai-providers", Detail: "saved"}
	// Only a configured name is logged: anything else could be the key.
	if i >= 0 {
		e.Name = provider
	}
	if invalid == nil && value == "" {
		e.Detail = "deleted"
	}
	defer func() { c.recordEntry(e, err) }()
	if i < 0 {
		return errNoAIProvider
	}
	if invalid != nil {
		return invalid
	}
	p := &settings.Providers[i]
	if metrics.Origin(ai.BaseURL(*p)) != metrics.Origin(origin) {
		return apierr.New(apierr.Conflict, "The provider changed: enter the API key again")
	}
	if err := c.clusters.Config().Writable(); err != nil {
		return err
	}
	stored := ""
	if value != "" {
		if err := ai.Validate(*p); err != nil {
			return err
		}
		// Bound to the origin: an edited URL must not get the key.
		stored = metrics.Origin(ai.BaseURL(*p)) + "\n" + value
	}
	if err := c.aiKeys.Set(provider, stored); err != nil {
		return apierr.New(apierr.Internal, "store the key: %v", err)
	}
	p.KeySaved = value != ""
	return c.saveAIConfig(settings)
}

func (c *Core) saveAIConfig(settings config.AI) error {
	if err := c.clusters.SetAI(settings, func(cfg *config.Config) error { return cfg.Save(c.dir) }); err != nil {
		return apierr.As(err)
	}
	return nil
}

// aiKey is the saved key of p, "" when there is none or it was saved for
// another origin.
func (c *Core) aiKey(p config.AIProvider) (string, error) {
	// An unsigned or rebuilt app makes the Keychain ask: only read what was
	// saved.
	if !p.KeySaved {
		return "", nil
	}
	stored, err := c.aiKeys.Get(p.Name)
	if err != nil {
		return "", apierr.New(apierr.Internal, "read the key: %v", err)
	}
	origin, key, _ := strings.Cut(stored, "\n")
	if origin != metrics.Origin(ai.BaseURL(p)) {
		return "", nil
	}
	return key, nil
}

// aiConfig is the settings of the provider named name; "" means the default,
// else the first.
func (c *Core) aiConfig(name string) (config.AIProvider, error) {
	settings := c.clusters.Config().AI
	if name == "" {
		name = settings.Default
	}
	if name == "" && len(settings.Providers) > 0 {
		name = settings.Providers[0].Name
	}
	p, ok := settings.Provider(name)
	switch {
	case len(settings.Providers) == 0:
		return p, apierr.New(apierr.Invalid, "Set up an AI provider in Settings")
	case !ok:
		return p, errNoAIProvider
	}
	return p, nil
}

// aiProvider is the provider aiConfig names, ready to use.
func (c *Core) aiProvider(name string) (config.AIProvider, ai.Provider, error) {
	p, err := c.aiConfig(name)
	if err != nil {
		return p, nil, err
	}
	key, err := c.aiKey(p)
	if err != nil {
		return p, nil, err
	}
	provider, err := c.newAI(p, key)
	return p, provider, err
}

// TestAIProvider sends one small request with one tool to the saved provider
// and records whether it takes tools. A failure is the status's Problem.
func (c *Core) TestAIProvider(ctx context.Context, name string) (st AIProviderStatus, err error) {
	p, ok := c.clusters.Config().AI.Provider(name)
	if !ok {
		return st, errNoAIProvider
	}
	st = AIProviderStatus{Name: name, KeySaved: p.KeySaved}
	var failed error
	defer func() {
		c.recordEntry(audit.Entry{Verb: "test-ai-provider", Resource: "ai-providers", Name: name}, failed)
	}()
	toolUse, failed := c.probeAI(ctx, name)
	if failed != nil {
		st.Problem = apierr.As(failed).Message
		return st, nil //nolint:nilerr // reported in the status
	}
	st.ToolUse = toolUse

	c.saveMu.Lock()
	defer c.saveMu.Unlock()
	settings := c.clusters.Config().AI
	i := slices.IndexFunc(settings.Providers, func(q config.AIProvider) bool { return q.Name == name })
	// Only for the endpoint and model that were asked.
	if i >= 0 && sameAIModel(settings.Providers[i], p) && settings.Providers[i].ToolUse != toolUse {
		settings.Providers[i].ToolUse = toolUse
		if err := c.saveAIConfig(settings); err != nil {
			return st, err
		}
	}
	return st, nil
}

// probeAI reports whether the provider takes a tool definition.
func (c *Core) probeAI(ctx context.Context, name string) (bool, error) {
	p, provider, err := c.aiProvider(name)
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, testAITimeout)
	defer cancel()
	events, err := provider.Stream(ctx, ai.ChatRequest{
		Messages:  []ai.Message{{Role: ai.RoleUser, Text: "Reply with the word ok."}},
		Tools:     []ai.ToolDef{{Name: "ping", Description: "Does nothing."}},
		MaxTokens: 64,
	})
	if err != nil {
		return false, err
	}
	for ev := range events {
		switch ev.Kind {
		case ai.EventDone:
			return true, nil
		case ai.EventError:
			if noToolUse(ev.Err, p.Model) {
				return false, nil
			}
			return false, apierr.As(ev.Err)
		}
	}
	return false, apierr.New(apierr.Unreachable, "%s did not answer in time", name)
}

// noToolUse reports whether the provider refused the request for its tool: a
// model without tool use says so, and can still diagnose.
func noToolUse(err error, model string) bool {
	var se *ai.StatusError
	if !errors.As(err, &se) || se.Status != http.StatusBadRequest && se.Status != http.StatusUnprocessableEntity {
		return false
	}
	// The model's own name may contain "tool".
	return strings.Contains(strings.ReplaceAll(strings.ToLower(se.Message), strings.ToLower(model), ""), "tool")
}

// sameAIModel reports whether requests to a and b reach the same model.
func sameAIModel(a, b config.AIProvider) bool {
	return a.Kind == b.Kind && a.BaseURL == b.BaseURL && a.Model == b.Model
}

// aiSettingsOf is cfg's AI settings as the UI shows them.
func aiSettingsOf(cfg *config.Config) config.AI {
	a := cfg.AI.Clone()
	if a.Providers == nil {
		a.Providers = []config.AIProvider{}
	}
	a.Redact = nonNil(a.Redact)
	if a.Preview == "" {
		a.Preview = config.AIPreviewFirst
	}
	return a
}

// changedAI is next as it is stored: KeySaved and ToolUse come from prev, and
// only changed settings are validated, so that hand-edited bad ones do not
// block the rest.
func changedAI(prev, next config.AI) (config.AI, error) {
	next = next.Clone()
	if next.Preview == config.AIPreviewFirst {
		next.Preview = ""
	}
	if len(next.Providers) == 0 {
		next.Providers = nil
	}
	if len(next.Redact) == 0 {
		next.Redact = nil
	}
	for i := range next.Providers {
		p := &next.Providers[i]
		old, ok := prev.Provider(p.Name)
		p.KeySaved = ok && old.KeySaved && metrics.Origin(ai.BaseURL(old)) == metrics.Origin(ai.BaseURL(*p))
		p.ToolUse = ok && old.ToolUse && sameAIModel(old, *p)
	}
	if next.Equal(prev) {
		return next, nil
	}
	return next, validAI(next)
}

func validAI(a config.AI) error {
	invalid := func(format string, args ...any) error { return apierr.New(apierr.Invalid, format, args...) }
	seen := map[string]bool{}
	for i, p := range a.Providers {
		if err := ai.Validate(p); err != nil {
			return invalid("AI provider %d: %s", i+1, apierr.As(err).Message)
		}
		if seen[p.Name] {
			return invalid("two AI providers are named %q", p.Name)
		}
		seen[p.Name] = true
	}
	if a.Default != "" && !seen[a.Default] {
		return invalid("the default AI provider is not in the list")
	}
	if !slices.Contains([]string{"", config.AIPreviewAlways, config.AIPreviewNever}, a.Preview) {
		return invalid("the AI preview must be always, first or never")
	}
	for i, pattern := range a.Redact {
		re, err := regexp.Compile(pattern)
		// One matching nothing-at-all would put a marker between every byte.
		if err != nil || re.MatchString("") {
			return invalid("redaction pattern %d is not a usable Go regular expression", i+1)
		}
	}
	return nil
}

// aiConsent is what of a change of the AI settings needs the user's approval,
// or "": it widens where cluster data may go, or stops showing it first.
func aiConsent(prev, next config.AI) string {
	var endpoints []string
	for _, p := range next.Providers {
		if ai.Loopback(ai.BaseURL(p)) {
			continue
		}
		origin := metrics.Origin(ai.BaseURL(p))
		old, ok := prev.Provider(p.Name)
		if ok && metrics.Origin(ai.BaseURL(old)) == origin && (old.Local || !p.Local) {
			continue
		}
		// The whole URL, escaped: what the requests go to.
		address := origin
		if u, err := url.Parse(ai.BaseURL(p)); err == nil {
			address = u.String()
		}
		line := fmt.Sprintf("%q at %s", p.Name, address)
		if p.Local {
			line += ", marked Local: also for local-only clusters"
		}
		endpoints = append(endpoints, line)
	}
	var parts []string
	if len(endpoints) > 0 {
		parts = append(parts, "Allow cluster data to be sent to these AI providers:\n"+strings.Join(endpoints, "\n"))
	}
	if next.Preview == config.AIPreviewNever && prev.Preview != config.AIPreviewNever {
		parts = append(parts, "Stop showing the preview of what is sent to AI providers.")
	}
	return strings.Join(parts, "\n\n")
}

// aiChanges describes a change of the AI settings for the audit log: names and
// origins, never patterns.
func aiChanges(prev, next config.AI) []string {
	var out []string
	add := func(verb string, p config.AIProvider) {
		line := fmt.Sprintf("ai provider %q %s", p.Name, verb)
		if ai.Validate(p) == nil {
			line += fmt.Sprintf(" (%s, %s, local %t)", p.Kind, clip(metrics.Origin(ai.BaseURL(p)), maxLoggedSetting), p.Local)
		}
		out = append(out, line)
	}
	for _, p := range next.Providers {
		old, ok := prev.Provider(p.Name)
		switch {
		case !ok:
			add("added", p)
		case old != p:
			add("changed", p)
		}
	}
	for _, p := range prev.Providers {
		if _, ok := next.Provider(p.Name); !ok {
			add("removed", p)
		}
	}
	if prev.Default != next.Default {
		out = append(out, fmt.Sprintf("ai default %q", clip(next.Default, maxLoggedSetting)))
	}
	if prev.Preview != next.Preview {
		out = append(out, fmt.Sprintf("ai preview %q", next.Preview))
	}
	if !slices.Equal(prev.Redact, next.Redact) {
		out = append(out, "ai redaction patterns changed")
	}
	if prev.LogContent != next.LogContent {
		out = append(out, fmt.Sprintf("ai logContent %t->%t", prev.LogContent, next.LogContent))
	}
	return out
}

// dropStaleAIKeys deletes the keys of providers that are gone or moved to
// another origin. A key that cannot be deleted is still bound to its origin.
func (c *Core) dropStaleAIKeys(prev, next config.AI) {
	for _, p := range prev.Providers {
		if now, _ := next.Provider(p.Name); p.KeySaved && !now.KeySaved {
			if err := c.aiKeys.Set(p.Name, ""); err != nil {
				c.recordEntry(audit.Entry{Verb: "set-ai-key", Resource: "ai-providers", Name: p.Name, Detail: "deleted"},
					apierr.New(apierr.Internal, "delete the key: %v", err))
			}
		}
	}
}

// validAIPolicyChange refuses a changed AI policy Spar does not know.
func validAIPolicyChange(prev, next config.ClusterTags) error {
	if p := next.AIPolicy; p != prev.AIPolicy && !slices.Contains([]string{"", config.AIPolicyOff, config.AIPolicyLocalOnly, config.AIPolicyAny}, p) {
		return apierr.New(apierr.Invalid, "the AI policy must be off, local-only or any")
	}
	return nil
}
