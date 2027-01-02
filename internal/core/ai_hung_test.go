package core

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
	fakerest "k8s.io/client-go/rest/fake"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/stream"
)

// hungKube is a cluster whose kubelet never answers a log request.
type hungKube struct{ kubernetes.Interface }

func (k hungKube) CoreV1() typedcorev1.CoreV1Interface { return hungCore{k.Interface.CoreV1()} }

type hungCore struct{ typedcorev1.CoreV1Interface }

func (c hungCore) Pods(ns string) typedcorev1.PodInterface {
	return hungPods{c.CoreV1Interface.Pods(ns)}
}

type hungPods struct{ typedcorev1.PodInterface }

func (hungPods) GetLogs(string, *corev1.PodLogOptions) *rest.Request {
	return (&fakerest.RESTClient{
		NegotiatedSerializer: scheme.Codecs.WithoutConversion(),
		Client: fakerest.CreateHTTPClient(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		}),
	}).Request()
}

func hungFixture(t *testing.T) *fixture {
	t.Helper()
	running := map[string]any{"running": map[string]any{}}
	f := newFixtureWith(t, false, object("v1", "Pod", "default", "web", map[string]any{
		"spec": map[string]any{"nodeName": "n1"},
		"status": map[string]any{"containerStatuses": []any{
			map[string]any{"name": "app", "state": running, "restartCount": int64(1)},
			map[string]any{"name": "sidecar", "state": running},
		}},
	}))
	dev := f.clusters["dev"]
	dev.conn.Kube = hungKube{dev.conn.Kube}
	require.NoError(t, f.core.ConnectCluster(context.Background(), "dev"))
	return f
}

func TestAIEvidence_HungKubelet(t *testing.T) {
	f := hungFixture(t)
	f.core.aiLogTimeout = 50 * time.Millisecond
	start := time.Now()
	askFixture(t, f)
	preview, err := f.core.PreviewAI(context.Background(), diagnose(stream.ObjectRef{Cluster: "dev", GVR: podGVR, Namespace: "default", Name: "web"}))
	require.NoError(t, err)
	body := preview.Body
	assert.Less(t, time.Since(start), aiGatherTimeout/3)
	assert.Contains(t, body, "[logs unavailable: timed out]")
	assert.Contains(t, body, "logs sidecar")
	assert.Contains(t, body, "nodeName")
}

func TestPreviewAI_GatherTimeout(t *testing.T) {
	f := hungFixture(t)
	f.core.aiGatherTimeout, f.core.aiLogTimeout = 100*time.Millisecond, time.Minute
	askFixture(t, f)
	_, err := f.core.PreviewAI(context.Background(), diagnose(stream.ObjectRef{Cluster: "dev", GVR: podGVR, Namespace: "default", Name: "web"}))
	require.Error(t, err)
	assert.Equal(t, apierr.Unavailable, codeOf(t, err))
	assert.Contains(t, err.Error(), "took too long")
}

func TestTools_LogsHungKubelet(t *testing.T) {
	f := hungFixture(t)
	f.core.aiLogTimeout = 50 * time.Millisecond
	model := askFixture(t, f, toolCall("get_logs", map[string]any{"cluster": "dev", "namespace": "default", "name": "web"}))
	start := time.Now()
	require.Empty(t, aiErrors(runAIToEnd(t, f, ask("dev"))))
	assert.Less(t, time.Since(start), 10*time.Second)
	got := model.results(t)
	require.Len(t, got, 1)
	assert.True(t, got[0].IsError)
	assert.Contains(t, got[0].Content, "took too long")
}
