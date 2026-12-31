//go:build envtest

package envtest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

// envtest serves no metrics.k8s.io APIService: every usage read says
// metrics-server is not installed.
func TestEnvtestMetricsNotInstalled(t *testing.T) {
	ctx := context.Background()
	admin := adminBackend(t, backendOpts{})
	pod := stream.ObjectRef{Cluster: admin.id, GVR: resources.GVR{Version: "v1", Resource: "pods"}, Namespace: "default", Name: "none"}

	_, podErr := admin.core.PodMetrics(ctx, admin.id, nil)
	_, nodeErr := admin.core.NodeMetrics(ctx, admin.id)
	_, containerErr := admin.core.ContainerMetrics(ctx, pod)
	for _, err := range []error{podErr, nodeErr, containerErr} {
		var e *apierr.Error
		require.ErrorAs(t, err, &e)
		require.Equal(t, apierr.NotFound, e.Code)
		require.Equal(t, "metrics-server is not installed", e.Message)
	}
}
