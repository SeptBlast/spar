package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func loadYAML(t *testing.T, content string) (*Config, string) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, fileName), []byte(content), 0o600))
	c, err := Load(dir)
	require.NoError(t, err)
	return c, dir
}

func TestConfig_AIKeysLoadWithoutWarnings(t *testing.T) {
	c, dir := loadYAML(t, `version: 1
ai:
  providers:
  - name: Claude
    kind: anthropic
    baseURL: https://api.anthropic.com
    model: m
    local: true
    contextWindow: 1000
    priceInPerMTok: 3
    priceOutPerMTok: 15
    keySaved: true
    toolUse: true
  default: Claude
  preview: always
  redact: ['corp-[0-9]+']
  logContent: true
clusters:
  a: {aiPolicy: local-only}
`)
	assert.Empty(t, c.Warnings())
	p, ok := c.AI.Provider("Claude")
	require.True(t, ok)
	assert.Equal(t, AIProvider{Name: "Claude", Kind: "anthropic", BaseURL: "https://api.anthropic.com", Model: "m", Local: true,
		ContextWindow: 1000, PriceInPerMTok: 3, PriceOutPerMTok: 15, KeySaved: true, ToolUse: true}, p)
	assert.Equal(t, "local-only", c.Clusters["a"].AIPolicy)
	require.NoError(t, c.Save(dir))
	again, err := Load(dir)
	require.NoError(t, err)
	assert.True(t, c.AI.Equal(again.AI))

	// A key written into the file is not read, and the next save drops it.
	bad, dir := loadYAML(t, `version: 1
ai:
  apiKey: sk-top-SECRET
  providers:
  - {name: Claude, kind: anthropic, model: m, apiKey: sk-nested-SECRET, token: t-SECRET, mdel: x}
`)
	warnings := strings.Join(bad.Warnings(), "\n")
	assert.Contains(t, warnings, "ai.apiKey: API keys are not read from config.yaml")
	assert.Contains(t, warnings, "ai.providers[0].apiKey: API keys are not read")
	assert.Contains(t, warnings, "ai.providers[0].token: API keys are not read")
	assert.Contains(t, warnings, "unknown key ai.providers[0].mdel (did you mean model?)")
	assert.NotContains(t, warnings, "SECRET")
	require.NoError(t, bad.Save(dir))
	saved, err := os.ReadFile(filepath.Join(dir, fileName))
	require.NoError(t, err)
	assert.NotContains(t, string(saved), "SECRET")
}

func TestAIPolicyDefault(t *testing.T) {
	for _, tc := range []struct {
		tags ClusterTags
		want string
	}{
		{ClusterTags{Production: true}, AIPolicyOff},
		{ClusterTags{}, AIPolicyAny},
		{ClusterTags{ReadOnly: true}, AIPolicyAny},
		{ClusterTags{Production: true, AIPolicy: AIPolicyAny}, AIPolicyAny},
		{ClusterTags{AIPolicy: AIPolicyLocalOnly}, AIPolicyLocalOnly},
		{ClusterTags{AIPolicy: AIPolicyOff}, AIPolicyOff},
		{ClusterTags{AIPolicy: "Any"}, AIPolicyOff},
	} {
		assert.Equal(t, tc.want, tc.tags.EffectiveAIPolicy(), "%+v", tc.tags)
	}
	c, _ := loadYAML(t, "clusters:\n  a: {aiPolicy: nope}\n")
	assert.Contains(t, strings.Join(c.Warnings(), "\n"), "clusters.a.aiPolicy: must be off, local-only or any")
}

func TestRestrictAI(t *testing.T) {
	tags := ClusterTags{}
	tags.RestrictAI(ClusterTags{})
	assert.Empty(t, tags.AIPolicy)
	tags.RestrictAI(ClusterTags{AIPolicy: AIPolicyLocalOnly})
	assert.Equal(t, AIPolicyLocalOnly, tags.AIPolicy)
	tags.RestrictAI(ClusterTags{AIPolicy: AIPolicyAny})
	assert.Equal(t, AIPolicyLocalOnly, tags.AIPolicy)
	tags.RestrictAI(ClusterTags{Production: true})
	assert.Equal(t, AIPolicyOff, tags.AIPolicy)
}

func TestAICloneSharesNothing(t *testing.T) {
	a := AI{Providers: []AIProvider{{Name: "a"}}, Redact: []string{"x"}}
	b := (&Config{AI: a}).Clone().AI
	b.Providers[0].Name, b.Redact[0] = "b", "y"
	assert.Equal(t, "a", a.Providers[0].Name)
	assert.Equal(t, "x", a.Redact[0])
	_, ok := a.Provider("zzz")
	assert.False(t, ok)
}
