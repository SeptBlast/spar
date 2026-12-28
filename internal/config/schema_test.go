package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/apierr"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, fileName), []byte(content), 0o600))
	return dir
}

func readConfig(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, fileName))
	require.NoError(t, err)
	return string(b)
}

func TestLegacyFileIsStampedOnSave(t *testing.T) {
	dir := writeConfig(t, "kubeconfigs: [/a]\nclusters:\n  prod: {production: true}\n")
	c, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, Version, c.Version)
	assert.Empty(t, c.Warnings(), "the v0 to v1 step changes nothing worth reporting")
	assert.True(t, c.Tags("prod").Production)

	require.NoError(t, c.Persist())
	assert.Contains(t, readConfig(t, dir), "version: 1\n")
}

func TestMigrationRewritesRawBeforeDecode(t *testing.T) {
	old := migrations[0]
	t.Cleanup(func() { migrations[0] = old })
	migrations[0] = func(m *rawMap) error {
		(*m)["kubeconfigs"] = (*m)["sources"]
		delete(*m, "sources")
		return nil
	}

	c, err := Load(writeConfig(t, "sources: [/a]\n"))
	require.NoError(t, err)
	assert.Equal(t, []string{"/a"}, c.Kubeconfigs)
	require.Len(t, c.Warnings(), 1)
	assert.Contains(t, c.Warnings()[0], "migrated from version 0 to 1")

	c, err = Load(writeConfig(t, "version: 1\nsources: [/a]\n"))
	require.NoError(t, err)
	assert.Empty(t, c.Kubeconfigs, "a current file is not migrated")
}

func TestNewerVersionIsNeverRewritten(t *testing.T) {
	content := "version: 7\ninformerGraceSeconds: soon\nclusters:\n  prod: {production: true, shiny: 1}\nshiny: true\n"
	dir := writeConfig(t, content)
	c, err := Load(dir)
	require.NoError(t, err)
	assert.True(t, c.Tags("prod").Production, "known fields still apply")
	require.NotEmpty(t, c.Warnings())
	assert.Equal(t, "config.yaml was written by a newer Spar (v7); settings changes are disabled to avoid data loss", c.Warnings()[0])

	for _, err := range []error{c.Persist(), c.Clone().Save(dir)} {
		require.Error(t, err)
		assert.Equal(t, apierr.Invalid, apierr.As(err).Code)
	}
	assert.Equal(t, content, readConfig(t, dir))
}

func TestInvalidVersionIsMalformed(t *testing.T) {
	for _, v := range []string{"-1", "1.5", "two"} {
		_, err := Load(writeConfig(t, "version: "+v+"\n"))
		require.Error(t, err, v)
		assert.Equal(t, apierr.Invalid, apierr.As(err).Code, v)
	}
}

func TestUnknownKeysWarnWithSuggestion(t *testing.T) {
	c, err := Load(writeConfig(t, `version: 1
hotbr: [a]
zzz: secret-value
clusters:
  prod: {readonly: true, prodution: true}
`))
	require.NoError(t, err)
	assert.Equal(t, []string{
		"unknown key clusters.prod.prodution (did you mean production?); Spar ignores it and drops it the next time it saves",
		"unknown key clusters.prod.readonly (did you mean readOnly?); it is read as readOnly and written that way on the next save",
		"unknown key hotbr (did you mean hotbar?); Spar ignores it and keeps it in the file",
		"unknown key zzz; Spar ignores it and keeps it in the file",
	}, c.Warnings())
	assert.True(t, c.Tags("prod").ReadOnly, "a guard spelled in the wrong case still applies")
}

func TestUnknownTopLevelKeysSurviveSave(t *testing.T) {
	dir := writeConfig(t, "version: 1\nplugins:\n  - {name: a, limit: 3}\nclusters:\n  prod: {readOnly: true}\n")
	c, err := Load(dir)
	require.NoError(t, err)
	c.Hotbar = []string{"prod"}
	require.NoError(t, c.Clone().Save(dir))

	got, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, []any{map[string]any{"name": "a", "limit": float64(3)}}, got.unknown["plugins"])
	assert.Equal(t, []string{"prod"}, got.Hotbar)
	assert.True(t, got.Tags("prod").ReadOnly)
}
