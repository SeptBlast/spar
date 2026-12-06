package core

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

func TestDisconnectClusterReleasesEverythingAndNeverRedials(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, configMap("cm", "default", "1"))
	cms := resources.GVR{Version: "v1", Resource: "configmaps"}
	sub, err := f.core.Subscribe(ctx, stream.Query{Clusters: []string{"dev"}, GVR: cms})
	require.NoError(t, err)
	d, _ := f.core.Debug(ctx)
	require.Positive(t, d.ActiveInformers)
	dials := f.dials.Load()

	require.NoError(t, f.core.DisconnectCluster(ctx, "dev"))

	infos, err := f.core.ListClusters(ctx)
	require.NoError(t, err)
	for _, i := range infos {
		if i.ID == "dev" {
			assert.Equal(t, cluster.Disconnected, i.State)
		}
	}
	// The table subscription ends with a "disconnected" error, not "expired".
	ev, ok := f.events.find(func(e event.Event) bool { return e.SubID == sub && e.Error != nil })
	require.True(t, ok, "subscription told the cluster went away")
	assert.Equal(t, apierr.Unreachable, ev.Error.Code)
	assert.Contains(t, ev.Error.Message, "disconnected")
	// Informers stop at once (no grace period) and nothing dials again.
	require.Eventually(t, func() bool {
		d, _ := f.core.Debug(ctx)
		return d.ActiveInformers == 0
	}, 5*time.Second, 20*time.Millisecond)
	_, err = f.core.Get(ctx, stream.ObjectRef{Cluster: "dev", GVR: cms, Namespace: "default", Name: "cm"}, GetOptions{})
	assert.Equal(t, apierr.Unreachable, codeOf(t, err))
	assert.Equal(t, dials, f.dials.Load(), "disconnect never dials")

	// Idempotent, and an unknown cluster is not_found.
	require.NoError(t, f.core.DisconnectCluster(ctx, "dev"))
	assert.Equal(t, apierr.NotFound, codeOf(t, f.core.DisconnectCluster(ctx, "nope")))
	// Reconnecting is an explicit action and works.
	require.NoError(t, f.core.ConnectCluster(ctx, "dev"))
}
