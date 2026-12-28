package cluster

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/config"
)

func TestBindTagsAppliesFromTheFirstInfo(t *testing.T) {
	p := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	rec := &recorder{}
	m := newMgr(t, rec, ManagerOptions{}, p)
	saves := 0
	persist := func(*config.Config) error { saves++; return nil }

	require.NoError(t, m.BindTags(p, "b", config.ClusterTags{Production: true}, persist))
	require.NoError(t, m.BindTags(p, "b", config.ClusterTags{Production: true}, persist))
	assert.Equal(t, 1, saves, "unchanged tags are not saved again")
	assert.Empty(t, rec.states())

	appendContext(t, p, "b")
	m.Reload()
	require.Len(t, rec.events, 1)
	assert.Equal(t, "b", rec.events[0].ID)
	assert.True(t, rec.events[0].Tags.Production)
	assert.True(t, m.Tags("b").Production)
	assert.False(t, m.Tags("a").Production)

	// A loaded context gains guards and keeps those it has.
	require.NoError(t, m.BindTags(p, "b", config.ClusterTags{ReadOnly: true}, persist))
	assert.Equal(t, config.ClusterTags{Production: true, ReadOnly: true}, m.Tags("b"))
	require.Len(t, rec.events, 2)
	assert.True(t, rec.events[1].Tags.ReadOnly)
}

func TestBindTagsRollsBackWhenPersistFails(t *testing.T) {
	p := writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser)
	m := newMgr(t, &recorder{}, ManagerOptions{}, p)
	err := m.BindTags(p, "b", config.ClusterTags{ReadOnly: true},
		func(*config.Config) error { return errors.New("disk full") })
	require.Error(t, err)
	assert.Empty(t, m.Config().Clusters)
}
