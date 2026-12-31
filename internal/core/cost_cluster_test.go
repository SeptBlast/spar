package core

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/config"
)

func setClusterCosts(t *testing.T, f *fixture, id string, costs *config.Costs) error {
	t.Helper()
	s, err := f.core.GetSettings(context.Background())
	require.NoError(t, err)
	tags := s.Clusters[id]
	tags.Costs = costs
	s.Clusters[id] = tags
	return f.core.SaveSettings(context.Background(), s)
}

func TestCost_ClusterPrices(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	setCosts(t, f, config.Costs{Currency: "EUR", CPUCoreHour: 0.04, GPUHour: map[string]float64{"H100": 2.5}})
	for _, id := range []string{"dev", "prod"} {
		seed(t, f.clusters[id],
			[]*corev1.Node{gpuNode("n1", "NVIDIA-H100-80GB-HBM3", "8", false, corev1.ConditionTrue)},
			[]*corev1.Pod{costPod("a", "a", "n1", "1", nil)})
	}
	require.NoError(t, setClusterCosts(t, f, "dev", &config.Costs{CPUCoreHour: 1, MemoryGiBHour: 0.5}))

	own, err := f.core.CostSummary(ctx, "dev", nil)
	require.NoError(t, err)
	assert.Equal(t, "cluster", own.Source)
	assert.Equal(t, "USD", own.Currency, "nothing is merged from the default block")
	n := line0(t, own.Namespaces)
	assert.InDelta(t, 0.5, n.CPUHour, 1e-9)
	assert.InDelta(t, 1, n.MemoryHour, 1e-9)
	assert.InDelta(t, 0, n.GPUHour, 1e-9, "a GPU key of the default block is not used")
	assert.Equal(t, []string{"NVIDIA-H100-80GB-HBM3"}, own.Unpriced)

	def, err := f.core.CostSummary(ctx, "prod", nil)
	require.NoError(t, err)
	assert.Equal(t, "default", def.Source)
	assert.Equal(t, "EUR", def.Currency)
	assert.InDelta(t, 2.52, line0(t, def.Namespaces).Total, 1e-9)

	require.NoError(t, setClusterCosts(t, f, "dev", &config.Costs{}))
	empty, err := f.core.CostSummary(ctx, "dev", nil)
	require.NoError(t, err)
	assert.Equal(t, "cluster", empty.Source)
	assert.False(t, empty.Priced, "an empty block still replaces the default")

	require.NoError(t, setClusterCosts(t, f, "dev", nil))
	back, err := f.core.CostSummary(ctx, "dev", nil)
	require.NoError(t, err)
	assert.Equal(t, "default", back.Source)
}

func TestCost_InvalidClusterPrices(t *testing.T) {
	ctx := context.Background()
	bad := &config.Costs{GPUHour: map[string]float64{"H100": 1, "h100": 2}}

	f := newFixture(t)
	err := setClusterCosts(t, f, "dev", bad)
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	assert.Contains(t, msgOf(t, err), `cluster "dev"`)

	err = f.core.SetClusterTags(ctx, "dev", config.ClusterTags{Costs: &config.Costs{CPUCoreHour: -1}})
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	assert.Contains(t, msgOf(t, err), `cluster "dev"`)

	// A hand-edited block.
	next := f.core.clusters.Config()
	next.SetTags("dev", config.ClusterTags{Costs: bad})
	require.NoError(t, f.core.clusters.UpdateConfig(next, nil))
	_, err = f.core.CostSummary(ctx, "dev", nil)
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	assert.Contains(t, msgOf(t, err), `cluster "dev"`)

	// It never stands in the way of a guard.
	tags := f.core.tags("dev")
	tags.ReadOnly = true
	require.NoError(t, f.core.SetClusterTags(ctx, "dev", tags))
	assert.True(t, f.core.tags("dev").ReadOnly)
}

func TestSaveSettingsAuditsOnlyChangedClusterPrices(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, setClusterCosts(t, f, "dev", &config.Costs{CPUCoreHour: 1}))
	assert.Contains(t, lastAudit(t, f).Detail, `cluster "dev": readOnly false->false, production false->false, prices default->own`)

	f.audit.reset()
	s, err := f.core.GetSettings(context.Background())
	require.NoError(t, err)
	require.NoError(t, f.core.SaveSettings(context.Background(), s))
	assert.NotContains(t, lastAudit(t, f).Detail, "cluster", "equal prices are no change")

	require.NoError(t, setClusterCosts(t, f, "dev", nil))
	assert.Contains(t, lastAudit(t, f).Detail, "prices own->default")
}

func lastAudit(t *testing.T, f *fixture) audit.Entry {
	t.Helper()
	all := f.audit.all()
	require.NotEmpty(t, all)
	return all[len(all)-1]
}

func TestSaveSettingsValidatesOnlyChangedPrices(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	next := f.core.clusters.Config()
	next.Costs = &config.Costs{CPUCoreHour: -1}
	next.SetTags("dev", config.ClusterTags{Costs: &config.Costs{CPUCoreHour: -1}})
	require.NoError(t, f.core.clusters.UpdateConfig(next, nil))

	s, err := f.core.GetSettings(ctx)
	require.NoError(t, err)
	tags := s.Clusters["dev"]
	tags.ReadOnly = true
	s.Clusters["dev"] = tags
	require.NoError(t, f.core.SaveSettings(ctx, s))
	assert.True(t, f.core.tags("dev").ReadOnly)

	err = setClusterCosts(t, f, "dev", &config.Costs{CPUCoreHour: -2})
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	assert.Contains(t, msgOf(t, err), `cluster "dev"`)

	s, err = f.core.GetSettings(ctx)
	require.NoError(t, err)
	s.Costs.CPUCoreHour = -2
	assert.Equal(t, apierr.Invalid, codeOf(t, f.core.SaveSettings(ctx, s)))
}

func TestClusterPriceChangeAudit(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, setClusterCosts(t, f, "dev", &config.Costs{CPUCoreHour: 1}))
	require.NoError(t, setClusterCosts(t, f, "dev", &config.Costs{CPUCoreHour: 1234}))
	detail := lastAudit(t, f).Detail
	assert.Contains(t, detail, "prices changed")
	assert.NotContains(t, detail, "own->own")
	assert.NotContains(t, detail, "1234")
}

func TestSaveSettingsKeepsPriceWarnings(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	next := f.core.clusters.Config()
	next.Costs = &config.Costs{CPUCoreHour: -1}
	next.SetTags("dev", config.ClusterTags{Costs: &config.Costs{CPUCoreHour: -1}})
	require.NoError(t, f.core.clusters.UpdateConfig(next, nil))

	warnings := func() []string {
		s, err := f.core.GetSettings(ctx)
		require.NoError(t, err)
		require.NoError(t, f.core.SaveSettings(ctx, s))
		s, err = f.core.GetSettings(ctx)
		require.NoError(t, err)
		return s.ConfigWarnings
	}
	got := warnings()
	require.Len(t, got, 2, "still invalid, so still reported")
	assert.True(t, strings.HasPrefix(got[0], "costs: "), got[0])
	assert.True(t, strings.HasPrefix(got[1], "clusters.dev.costs: "), got[1])

	s, err := f.core.GetSettings(ctx)
	require.NoError(t, err)
	s.Costs = config.Costs{CPUCoreHour: 1}
	tags := s.Clusters["dev"]
	tags.Costs = nil
	s.Clusters["dev"] = tags
	require.NoError(t, f.core.SaveSettings(ctx, s))
	assert.Empty(t, warnings())
}
