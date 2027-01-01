//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/core"
)

const askSecret = "hunter2-e2e-secret"

// scriptedModel is an OpenAI-compatible endpoint that asks for calls first and
// then answers; no real model runs in CI.
type scriptedModel struct {
	mu     sync.Mutex
	calls  [][2]string // name, arguments
	bodies []string
}

func (m *scriptedModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	m.mu.Lock()
	m.bodies = append(m.bodies, string(body))
	first := len(m.bodies) == 1
	m.mu.Unlock()
	delta, reason := map[string]any{"content": "done"}, "stop"
	if first {
		var calls []any
		for i, c := range m.calls {
			calls = append(calls, map[string]any{"index": i, "id": fmt.Sprintf("c%d", i), "type": "function",
				"function": map[string]any{"name": c[0], "arguments": c[1]}})
		}
		delta, reason = map[string]any{"tool_calls": calls}, "tool_calls"
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, choice := range []any{
		map[string]any{"index": 0, "delta": delta, "finish_reason": nil},
		map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": reason},
	} {
		b, _ := json.Marshal(map[string]any{"id": "1", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{choice}})
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

// toolResults are the tool messages of the last request.
func (m *scriptedModel) toolResults(t *testing.T) []string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal([]byte(m.bodies[len(m.bodies)-1]), &req))
	var out []string
	for _, msg := range req.Messages {
		var s string
		if msg.Role == "tool" {
			require.NoError(t, json.Unmarshal(msg.Content, &s))
			out = append(out, s)
		}
	}
	return out
}

func TestE2EAskTools(t *testing.T) {
	model := &scriptedModel{}
	srv := httptest.NewServer(model)
	defer srv.Close()
	e := setupAI(t, config.AI{Providers: []config.AIProvider{
		{Name: "p", Kind: "openaicompat", BaseURL: srv.URL + "/v1", Model: "m", Local: true, ToolUse: true, ContextWindow: 200_000},
	}})
	ctx := context.Background()
	e.installPrometheus(t)
	e.runPod(t, "talker", `echo "password=`+askSecret+`"; sleep 3600`)
	_, err := e.kube.CoreV1().Secrets(e.ns).Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "creds"}, StringData: map[string]string{"db-password": askSecret},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = e.kube.CoreV1().ConfigMaps(e.ns).Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "big"},
		Data:       map[string]string{"a": "password=" + askSecret, "b": strings.Repeat("some words here\n", 5000)},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		st, err := e.core.TestMetricsSource(ctx, e.id, config.MetricsSource{}, "")
		if assert.NoError(c, err) {
			assert.Empty(c, st.Problem)
		}
	}, 3*time.Minute, 5*time.Second)

	gvr := func(resource string) string { return `{"version":"v1","resource":"` + resource + `"}` }
	at := `"cluster":"` + e.id + `","namespace":"` + e.ns + `"`
	model.calls = [][2]string{
		{"list_resources", `{` + at + `,"gvr":` + gvr("secrets") + `}`},
		{"get_resource", `{` + at + `,"gvr":` + gvr("configmaps") + `,"name":"big"}`},
		{"get_events", `{` + at + `}`},
		{"get_logs", `{` + at + `,"name":"talker","tail":9999}`},
		{"query_metrics", `{"cluster":"` + e.id + `","promql":"up"}`},
	}
	// Prometheus answers before its first scrape; ask again until up has a series.
	var got []string
	for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(5 * time.Second) {
		model.mu.Lock()
		model.bodies = nil
		model.mu.Unlock()
		id, err := e.core.StartAI(ctx, core.AIRequest{Feature: "ask", Clusters: []string{e.id}, Text: "what is wrong?"})
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			_, _, closed := e.ev.session(id)
			return closed != nil
		}, time.Minute, 100*time.Millisecond)
		got = model.toolResults(t)
		if len(got) == len(model.calls) && strings.Contains(got[4], "job=") || time.Now().After(deadline) {
			break
		}
	}

	require.Len(t, got, len(model.calls))
	for i, want := range []string{"db-password", "[truncated]", "talker", "password=[REDACTED]", "job="} {
		assert.Contains(t, got[i], want, model.calls[i][0])
		assert.False(t, strings.HasPrefix(got[i], "error: "), got[i])
		assert.NotContains(t, got[i], askSecret, model.calls[i][0])
		assert.LessOrEqual(t, len(got[i]), 32<<10+200, model.calls[i][0])
	}
}
