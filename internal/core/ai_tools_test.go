package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/ai"
	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/stream"
)

// toolAI is a provider with tool use that replies with what script returns.
type toolAI struct {
	mu     sync.Mutex
	reqs   []ai.ChatRequest
	script func(turn int) []ai.Event
	window int // 200k when zero
}

func (s *toolAI) Name() string { return "p" }
func (s *toolAI) Capabilities() ai.Caps {
	window := s.window
	if window == 0 {
		window = 200_000
	}
	return ai.Caps{ToolUse: true, ContextWindow: window}
}

func (s *toolAI) Stream(_ context.Context, req ai.ChatRequest) (<-chan ai.Event, error) {
	s.mu.Lock()
	s.reqs = append(s.reqs, req)
	turn := len(s.reqs)
	s.mu.Unlock()
	events := s.script(turn)
	ch := make(chan ai.Event, len(events))
	for _, ev := range events {
		ch <- ev
	}
	close(ch)
	return ch, nil
}

func (s *toolAI) requests() []ai.ChatRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reqs
}

// results are the tool results of the last request.
func (s *toolAI) results(t *testing.T) []ai.ToolResult {
	t.Helper()
	reqs := s.requests()
	require.NotEmpty(t, reqs)
	var out []ai.ToolResult
	for _, m := range reqs[len(reqs)-1].Messages {
		if m.ToolResult != nil {
			out = append(out, *m.ToolResult)
		}
	}
	return out
}

func toolCall(name string, args any) ai.Event {
	b, _ := json.Marshal(args)
	return ai.Event{Kind: ai.EventToolCall, Call: &ai.ToolCall{ID: name + string(b), Name: name, Args: b}}
}

// once asks for the calls and then answers.
func once(calls ...ai.Event) func(int) []ai.Event {
	return func(turn int) []ai.Event {
		if turn == 1 {
			return append(calls, ai.Event{Kind: ai.EventDone})
		}
		return textReply("All fine.")
	}
}

// askFixture is f with the provider "p", which model plays.
func askFixture(t *testing.T, f *fixture, calls ...ai.Event) *toolAI {
	t.Helper()
	f.core.aiKeys = &fakeSecrets{values: map[string]string{}}
	model := &toolAI{script: once(calls...)}
	f.core.newAI = func(config.AIProvider, string) (ai.Provider, error) { return model, nil }
	saveAI(t, f, config.AI{Providers: []config.AIProvider{{Name: "p", Kind: "openaicompat", BaseURL: "http://localhost:1/v1", Model: "m"}}})
	f.audit.reset()
	return model
}

func ask(clusters ...string) AIRequest {
	return AIRequest{Feature: "ask", Clusters: clusters, Text: "what is wrong?"}
}

func gvrArg(resource string) map[string]any {
	return map[string]any{"version": "v1", "resource": resource}
}

func getCall(cluster, resource, name string) ai.Event {
	return toolCall("get_resource", map[string]any{"cluster": cluster, "gvr": gvrArg(resource), "namespace": "default", "name": name})
}

func aiErrors(events []AIEvent) []*apierr.Error {
	var out []*apierr.Error
	for _, e := range events {
		if e.Kind == "error" {
			out = append(out, e.Error)
		}
	}
	return out
}

func read(f *fixture, cluster string) int {
	n := 0
	for _, a := range f.clusters[cluster].dyn.Actions() {
		if a.GetVerb() == "get" || a.GetVerb() == "list" {
			n++
		}
	}
	return n
}

const secretValue = "hunter2-very-secret"

func TestTools_SecretNeverSent(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte(secretValue))
	sec := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Secret", "type": "Opaque",
		"metadata": map[string]any{"name": "s1", "namespace": "default",
			"annotations": map[string]any{"note": secretValue}, "labels": map[string]any{"l": secretValue}},
		"data":       map[string]any{"db-password": encoded},
		"stringData": map[string]any{"extra-key": secretValue},
	}}
	cm := configMap("cm1", "default", "1")
	cm.Object["data"] = map[string]any{"config": "password=" + secretValue}
	f := newFixture(t, sec, cm)
	model := askFixture(t, f,
		getCall("dev", "secrets", "s1"),
		toolCall("list_resources", map[string]any{"cluster": "dev", "gvr": gvrArg("secrets")}),
		getCall("dev", "configmaps", "cm1"),
		toolCall("list_resources", map[string]any{"cluster": "dev", "gvr": gvrArg("configmaps"), "namespace": "default"}),
	)
	events := runAIToEnd(t, f, ask("dev"))
	require.Empty(t, aiErrors(events))

	got := model.results(t)
	require.Len(t, got, 4)
	for _, res := range got[:2] {
		assert.False(t, res.IsError, res.Content)
		assert.Contains(t, res.Content, "db-password")
		assert.Contains(t, res.Content, "extra-key")
		assert.NotContains(t, res.Content, "annotations")
	}
	assert.Contains(t, got[2].Content, "[REDACTED]")
	for _, req := range model.requests() {
		body := ai.RequestBody(req)
		assert.NotContains(t, body, secretValue)
		assert.NotContains(t, body, encoded)
	}
	for _, e := range events {
		if e.Tool != nil {
			assert.NotContains(t, e.Tool.Result, secretValue)
		}
	}
}

func TestTools_PolicyPerCluster(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, configMap("cm1", "default", "1"))
	model := askFixture(t, f, getCall("ro", "configmaps", "cm1"), getCall("dev", "configmaps", "cm1"))
	setPolicy(t, f, "ro", config.AIPolicyOff)
	events := runAIToEnd(t, f, ask("dev", "ro"))
	require.Empty(t, aiErrors(events))
	got := model.results(t)
	require.Len(t, got, 2)
	assert.True(t, got[0].IsError)
	assert.Contains(t, got[0].Content, "AI is off for cluster ro")
	assert.False(t, got[1].IsError, got[1].Content)
	assert.Zero(t, read(f, "ro"), "the refused cluster was read")
	assert.NotContains(t, model.requests()[0].System, "ro,", "a refused cluster is not offered")

	// local-only with a provider that is not local is refused too.
	setPolicy(t, f, "ro", config.AIPolicyLocalOnly)
	model2 := askFixture(t, f, getCall("ro", "configmaps", "cm1"))
	runAIToEnd(t, f, ask("dev"))
	assert.Contains(t, model2.results(t)[0].Content, "cluster ro allows only local AI providers")
	assert.Zero(t, read(f, "ro"))

	// A thread that read a cluster since switched off is refused, though the
	// follow-up asks only about an allowed one.
	thread := events[0].ThreadID
	before := len(model2.requests())
	setPolicy(t, f, "ro", config.AIPolicyAny)
	setPolicy(t, f, "dev", config.AIPolicyOff)
	_, err := f.core.StartAI(ctx, AIRequest{Feature: "ask", ThreadID: thread, Text: "and now?", Clusters: []string{"ro"}})
	require.Error(t, err)
	assert.Equal(t, apierr.Forbidden, codeOf(t, err))
	assert.Equal(t, "AI is off for cluster dev", msgOf(t, err))
	assert.Len(t, model2.requests(), before)
}

func TestTools_PolicyChangeMidLoop(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "1"))
	model := askFixture(t, f)
	model.script = func(int) []ai.Event {
		return []ai.Event{getCall("ro", "configmaps", "cm1"), {Kind: ai.EventDone}}
	}
	// ro is switched off while it is being read: what was read is not sent.
	f.clusters["ro"].dyn.PrependReactor("get", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		tags := f.core.tags("ro")
		tags.AIPolicy = config.AIPolicyOff
		require.NoError(t, f.core.SetClusterTags(context.Background(), "ro", tags))
		return false, nil, nil
	})
	events := runAIToEnd(t, f, ask("dev", "ro"))
	errs := aiErrors(events)
	require.Len(t, errs, 1)
	assert.Equal(t, apierr.Forbidden, errs[0].Code)
	assert.Len(t, model.requests(), 1)
}

func TestTools_NotConnected(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "1"))
	model := askFixture(t, f, getCall("ro", "configmaps", "cm1"), getCall("nope", "configmaps", "cm1"), getCall("prod", "configmaps", "cm1"))
	require.NoError(t, f.core.DisconnectCluster(context.Background(), "ro"))
	setPolicy(t, f, "prod", config.AIPolicyAny)
	dials := f.dials.Load()
	require.Empty(t, aiErrors(runAIToEnd(t, f, ask("dev", "ro"))))
	got := model.results(t)
	require.Len(t, got, 3)
	assert.Contains(t, got[0].Content, "not connected")
	assert.Contains(t, got[1].Content, "not in the scope")
	assert.Contains(t, got[2].Content, "not in the scope")
	assert.Equal(t, dials, f.dials.Load(), "a connection was opened")
	assert.Zero(t, read(f, "prod"))
}

func TestTools_Caps(t *testing.T) {
	big := configMap("big", "default", "1")
	big.Object["data"] = map[string]any{"blob": strings.Repeat("some words here\n", 10_000)}
	pod := &corev1.Pod{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"}, ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"}}
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(pod)
	require.NoError(t, err)
	f := newFixture(t, big, &unstructured.Unstructured{Object: m})
	p := newProm(t)
	var series []string
	for i := range 60 {
		series = append(series, fmt.Sprintf(`{"metric":{"pod":"p%02d","password":"%s"},"value":[1,"1"],"values":[[1,"1"],[16,"2"]]}`, i, secretValue))
	}
	var queries []string
	p.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Path+" "+r.URL.Query().Get("query"))
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[` + strings.Join(series, ",") + `]}}`))
	})
	setSource(t, f, "dev", config.MetricsSource{Mode: "url", URL: p.URL})
	model := askFixture(t, f,
		getCall("dev", "configmaps", "big"),
		toolCall("get_logs", map[string]any{"cluster": "dev", "namespace": "default", "name": "web", "tail": 9999}),
		toolCall("query_metrics", map[string]any{"cluster": "dev", "promql": "up"}),
		toolCall("query_metrics", map[string]any{"cluster": "dev", "promql": "rate(x[5m])", "range": "1h"}),
		toolCall("query_metrics", map[string]any{"cluster": "dev", "promql": "up", "range": "30d"}),
		toolCall("query_metrics", map[string]any{"cluster": "ro", "promql": "up"}),
	)
	require.Empty(t, aiErrors(runAIToEnd(t, f, ask("dev", "ro"))))
	got := model.results(t)
	require.Len(t, got, 6)
	assert.LessOrEqual(t, len(got[0].Content), 32<<10+200)
	assert.Contains(t, got[0].Content, "[truncated]")

	var tail *int64
	for _, a := range f.clusters["dev"].kube.Actions() {
		if g, ok := a.(k8stesting.GenericAction); ok && a.GetSubresource() == "log" {
			tail = g.GetValue().(*corev1.PodLogOptions).TailLines
		}
	}
	require.NotNil(t, tail)
	assert.EqualValues(t, 500, *tail)
	assert.Contains(t, got[1].Content, "fake logs")

	assert.Contains(t, got[2].Content, "p49")
	assert.NotContains(t, got[2].Content, "p50", "more than 50 series")
	assert.Contains(t, got[2].Content, "[truncated]")
	assert.NotContains(t, got[2].Content, secretValue)
	assert.Equal(t, []string{"/api/v1/query up", "/api/v1/query_range rate(x[5m])"}, queries)
	assert.True(t, got[4].IsError)
	assert.True(t, got[5].IsError, "no metrics source")
}

func TestTools_RBACForbidden(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "1"))
	model := askFixture(t, f, getCall("dev", "configmaps", "cm1"), toolCall("get_events", map[string]any{"cluster": "dev", "namespace": "default"}))
	f.clusters["dev"].dyn.PrependReactor("get", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewForbidden(cmGVR.ToSchema().GroupResource(), "cm1", nil)
	})
	f.clusters["dev"].kube.PrependReactor("list", "events", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, &corev1.EventList{Items: []corev1.Event{{
			InvolvedObject: corev1.ObjectReference{Kind: "Pod", Namespace: "default", Name: "web"},
			Type:           "Warning", Reason: "Failed", Message: "bad password=" + secretValue,
		}}}, nil
	})
	events := runAIToEnd(t, f, ask("dev"))
	require.Empty(t, aiErrors(events))
	got := model.results(t)
	require.Len(t, got, 2)
	assert.True(t, got[0].IsError)
	assert.Contains(t, got[0].Content, "forbidden")
	assert.Contains(t, got[1].Content, "Pod default/web")
	assert.NotContains(t, got[1].Content, secretValue)
	assert.Len(t, model.requests(), 2)
}

func TestTools_ObjectEventsAndCache(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, configMap("cm1", "default", "1"), configMap("cm2", "other", "1"))
	_, err := f.core.Subscribe(ctx, stream.Query{Clusters: []string{"dev"}, GVR: cmGVR})
	require.NoError(t, err)
	before := read(f, "dev")
	model := askFixture(t, f,
		getCall("dev", "configmaps", "cm1"),
		toolCall("list_resources", map[string]any{"cluster": "dev", "gvr": gvrArg("configmaps"), "namespace": "default"}),
		toolCall("get_events", map[string]any{"cluster": "dev", "gvr": gvrArg("configmaps"), "namespace": "default", "name": "cm1"}),
	)
	require.Empty(t, aiErrors(runAIToEnd(t, f, ask("dev"))))
	got := model.results(t)
	require.Len(t, got, 3)
	assert.Equal(t, before, read(f, "dev"), "the cache holds what was read")
	assert.Contains(t, got[1].Content, "cm1")
	assert.NotContains(t, got[1].Content, "cm2")
	assert.False(t, got[2].IsError, got[2].Content)
}

func TestStartAI_Ask(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, configMap("cm1", "default", "1"))
	model := askFixture(t, f, getCall("dev", "configmaps", "cm1"))

	preview, err := f.core.PreviewAI(ctx, ask("dev"))
	require.NoError(t, err)
	assert.Empty(t, model.requests())
	assert.Contains(t, preview.Body, "what is wrong?")
	assert.Contains(t, preview.Body, "[tool query_metrics]")
	req := ask("dev")
	req.PreviewID = preview.PreviewID
	events := runAIToEnd(t, f, req)
	assert.Equal(t, preview.Body, ai.RequestBody(model.requests()[0]))

	var kinds []string
	for _, e := range events {
		kinds = append(kinds, e.Kind)
	}
	assert.Equal(t, []string{"text", "tool-call", "tool-result", "text", "usage"}, kinds)
	assert.Equal(t, "get_resource", events[1].Tool.Name)
	assert.Contains(t, events[2].Tool.Result, "cm1")

	entries := f.audit.all()
	require.Len(t, entries, 2, "one entry per model request")
	for _, e := range entries {
		assert.Equal(t, "ai", e.Verb)
		assert.Equal(t, "ask", e.Feature)
		assert.Equal(t, "dev", e.Cluster)
		assert.Equal(t, "m", e.Model)
	}
	assert.Equal(t, 120, entries[1].InputTokens)

	// A follow-up keeps the history.
	f.audit.reset()
	follow := runAIToEnd(t, f, AIRequest{Feature: "ask", ThreadID: events[0].ThreadID, Text: "why?"})
	require.Empty(t, aiErrors(follow))
	last := model.requests()[2]
	require.Len(t, last.Messages, 5)
	assert.Equal(t, "why?", last.Messages[4].Text)
	assert.Len(t, last.Tools, 5)

	_, err = f.core.StartAI(ctx, AIRequest{Feature: "diagnose", ThreadID: events[0].ThreadID, Object: &aiRef})
	require.Error(t, err)
}

func TestStartAI_AskRefused(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	askFixture(t, f)
	for name, c := range map[string]struct {
		req  AIRequest
		code apierr.Code
	}{
		"no clusters":  {AIRequest{Feature: "ask", Text: "q"}, apierr.Invalid},
		"no question":  {AIRequest{Feature: "ask", Clusters: []string{"dev"}}, apierr.Invalid},
		"unknown":      {ask("nope"), apierr.NotFound},
		"all refused":  {ask("prod"), apierr.Forbidden},
		"gone thread":  {AIRequest{Feature: "ask", ThreadID: "x", Text: "q"}, apierr.NotFound},
		"over budget":  {AIRequest{Feature: "ask", Clusters: []string{"dev"}, Text: strings.Repeat("a ", 300_000)}, apierr.Invalid},
		"unknown kind": {AIRequest{Feature: "nope", Clusters: []string{"dev"}, Text: "q"}, apierr.Invalid},
	} {
		_, err := f.core.StartAI(ctx, c.req)
		require.Error(t, err, name)
		assert.Equal(t, c.code, codeOf(t, err), name)
	}

	_, model := diagnoseFixture(t, false)
	f.core.newAI = func(config.AIProvider, string) (ai.Provider, error) { return model, nil }
	_, err := f.core.StartAI(ctx, ask("dev"))
	require.Error(t, err)
	assert.Equal(t, "This provider can't use tools", msgOf(t, err))
}

// askThread asks, and returns the thread's id once the reply is over.
func askThread(t *testing.T, f *fixture, req AIRequest) string {
	t.Helper()
	events := runAIToEnd(t, f, req)
	require.Empty(t, aiErrors(events))
	return events[0].ThreadID
}

func followUp(thread string, clusters ...string) AIRequest {
	return AIRequest{Feature: "ask", ThreadID: thread, Text: "and now?", Clusters: clusters}
}

func setPatterns(t *testing.T, f *fixture, patterns ...string) {
	t.Helper()
	s := f.core.clusters.Config().AI
	s.Redact = patterns
	saveAI(t, f, s)
}

func lastBody(model *toolAI) string {
	reqs := model.requests()
	return ai.RequestBody(reqs[len(reqs)-1])
}

func podObject(t *testing.T, name string) *unstructured.Unstructured {
	t.Helper()
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&corev1.Pod{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
	})
	require.NoError(t, err)
	return &unstructured.Unstructured{Object: m}
}

func kubeEvent(name, message string, at int64) corev1.Event {
	return corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: name, Namespace: "default"},
		InvolvedObject: corev1.ObjectReference{Kind: "Pod", Namespace: "default", Name: "web"},
		Type:           "Warning", Reason: "Failed", Message: message, LastTimestamp: metav1.Unix(at, 0),
	}
}

func TestTools_EventMessageRedactedBeforeItIsOneLine(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "1"))
	model := askFixture(t, f,
		toolCall("get_events", map[string]any{"cluster": "dev", "namespace": "default"}),
		toolCall("get_events", map[string]any{"cluster": "dev", "gvr": gvrArg("configmaps"), "namespace": "default", "name": "cm1"}),
	)
	// The last pattern matches only once the message is one line.
	setPatterns(t, f, `(?m)^internal .*$`, "corp secret5")
	message := "bad config:\nrequirepass hunter2\nargs:\n- --password\n- hunter3\ninternal hunter4\ncorp\nsecret5"
	f.clusters["dev"].kube.PrependReactor("list", "events", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, &corev1.EventList{Items: []corev1.Event{kubeEvent("e", message, 1)}}, nil
	})
	askThread(t, f, ask("dev"))
	got := model.results(t)
	require.Len(t, got, 2)
	for _, res := range got {
		assert.Contains(t, res.Content, "bad config:")
		for _, secret := range []string{"hunter2", "hunter3", "hunter4", "secret5"} {
			assert.NotContains(t, res.Content, secret)
		}
	}
}

func TestStartAI_AskFollowUpRedactsHistory(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "1"))
	model := askFixture(t, f)
	model.script = func(turn int) []ai.Event {
		if turn == 1 {
			return []ai.Event{
				getCall("dev", "configmaps", "zzz-topsecret"),
				toolCall("list_resources", map[string]any{"cluster": "dev", "gvr": gvrArg("configmaps"), "labelSelector": "password=topsecret"}),
				{Kind: ai.EventDone},
			}
		}
		return textReply("The name is topsecret.")
	}
	thread := askThread(t, f, ask("dev"))
	setPatterns(t, f, "topsecret")
	askThread(t, f, followUp(thread))
	assert.NotContains(t, lastBody(model), "topsecret")
	reqs := model.requests()
	results := 0
	for _, m := range reqs[len(reqs)-1].Messages {
		for _, call := range m.ToolCalls {
			assert.True(t, json.Valid(call.Args), string(call.Args))
		}
		if res := m.ToolResult; res != nil {
			results++
			header, _, _ := strings.Cut(res.Content, "\n")
			assert.Regexp(t, `^<cluster-data source="[^"<>]*">$`, header)
			assert.True(t, strings.HasSuffix(res.Content, "\n</cluster-data>"), res.Content)
		}
	}
	assert.Equal(t, 2, results)
}

func TestTools_PatternChangeMidLoop(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "1"))
	model := askFixture(t, f, getCall("dev", "configmaps", "cm1"))
	f.clusters["dev"].dyn.PrependReactor("get", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		setPatterns(t, f, "later")
		return false, nil, nil
	})
	errs := aiErrors(runAIToEnd(t, f, ask("dev")))
	require.Len(t, errs, 1)
	assert.Equal(t, apierr.Conflict, errs[0].Code)
	assert.Len(t, model.requests(), 1)
}

func TestTools_UserPatternsOnLogs(t *testing.T) {
	f := newFixture(t, podObject(t, "web"))
	model := askFixture(t, f, toolCall("get_logs", map[string]any{"cluster": "dev", "namespace": "default", "name": "web"}))
	setPatterns(t, f, "fake logs")
	askThread(t, f, ask("dev"))
	got := model.results(t)
	require.Len(t, got, 1)
	assert.Contains(t, got[0].Content, "[REDACTED]")
	assert.NotContains(t, got[0].Content, "fake logs")
}

func TestTools_ErrorMessagesRedacted(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "1"))
	model := askFixture(t, f, getCall("dev", "configmaps", "cm1"))
	f.clusters["dev"].dyn.PrependReactor("get", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewBadRequest("webhook said password=" + secretValue)
	})
	askThread(t, f, ask("dev"))
	got := model.results(t)
	require.Len(t, got, 1)
	assert.True(t, got[0].IsError)
	assert.Contains(t, got[0].Content, "webhook said")
	assert.NotContains(t, got[0].Content, secretValue)
}

func TestTools_PromQLLimit(t *testing.T) {
	f := newFixture(t)
	p := newProm(t)
	setSource(t, f, "dev", config.MetricsSource{Mode: "url", URL: p.URL})
	query := func(n int) ai.Event {
		return toolCall("query_metrics", map[string]any{"cluster": "dev", "promql": strings.Repeat("a", n)})
	}
	model := askFixture(t, f, query(4<<10+1), query(4<<10))
	askThread(t, f, ask("dev"))
	got := model.results(t)
	require.Len(t, got, 2)
	assert.Contains(t, got[0].Content, "too long")
	assert.False(t, got[1].IsError, got[1].Content)
	paths, _ := p.requests()
	assert.Len(t, paths, 1)
}

// A cluster that was only offered, and never read, does not hold back the
// thread; one that was read does.
func TestStartAI_AskThreadHoldsWhatWasRead(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, configMap("cm1", "default", "1"))
	askFixture(t, f, getCall("ro", "configmaps", "cm1"))
	thread := askThread(t, f, ask("dev", "ro"))
	setPolicy(t, f, "dev", config.AIPolicyOff)
	askThread(t, f, followUp(thread, "ro"))

	setPolicy(t, f, "dev", config.AIPolicyAny)
	setPolicy(t, f, "ro", config.AIPolicyOff)
	_, err := f.core.StartAI(ctx, followUp(thread, "dev"))
	require.Error(t, err)
	assert.Equal(t, "AI is off for cluster ro", msgOf(t, err))
}

// The system prompt names every cluster in scope: none may have been switched
// off since the preview.
func TestStartAI_AskPolicyChangeAfterPreview(t *testing.T) {
	f := newFixture(t)
	model := askFixture(t, f)
	req := previewAs(t, f, ask("dev", "ro"))
	setPolicy(t, f, "ro", config.AIPolicyOff)
	id, err := f.core.StartAI(context.Background(), req)
	if err == nil {
		waitClosed(t, f, id)
		assert.NotNil(t, sessionError(t, f, id))
	}
	assert.Empty(t, model.requests())
}

func TestTools_OldResultsDroppedOnFollowUp(t *testing.T) {
	big := configMap("big", "default", "1")
	big.Object["data"] = map[string]any{"blob": strings.Repeat("some words here\n", 3000)}
	f := newFixture(t, big)
	model := askFixture(t, f, getCall("dev", "configmaps", "big"))
	thread := askThread(t, f, ask("dev"))
	model.window = 8192
	askThread(t, f, followUp(thread))
	got := model.results(t)
	require.Len(t, got, 1)
	assert.Equal(t, "[dropped to fit the context window]", got[0].Content)
}

func TestTools_UnknownResources(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "1"))
	call := func(name, resource, object string) ai.Event {
		args := map[string]any{"cluster": "dev", "gvr": gvrArg(resource)}
		if object != "" {
			args["name"] = object
		}
		return toolCall(name, args)
	}
	model := askFixture(t, f,
		call("get_resource", "watch", "secrets"), call("get_resource", "proxy", "x"),
		call("get_resource", "widgets", "x"), call("list_resources", "watch", ""), call("get_events", "watch", "secrets"),
		call("get_resource", "pods/log", "x"),
	)
	// Discovery and the CRD watch are made before the requests are counted.
	_, err := f.core.ListResourceTypes(context.Background(), "dev")
	require.NoError(t, err)
	dyn := len(f.clusters["dev"].dyn.Actions())
	askThread(t, f, ask("dev"))
	got := model.results(t)
	require.Len(t, got, 6)
	for i, res := range got {
		assert.True(t, res.IsError, res.Content)
		want := "serves no resource type"
		if i == len(got)-1 {
			want = "invalid resource type" // refused before discovery is asked
		}
		assert.Contains(t, res.Content, want)
	}
	for _, a := range f.clusters["dev"].dyn.Actions()[dyn:] {
		assert.Equal(t, "customresourcedefinitions", a.GetResource().Resource, "a request was made: %v", a)
	}
}

// limitRecorder records the Limit of each namespaced list of configmaps and
// pods.
type limitRecorder struct {
	dynamic.Interface
	limits *[]int64
}

func (d limitRecorder) Resource(gvr schema.GroupVersionResource) dynamic.NamespaceableResourceInterface {
	r := d.Interface.Resource(gvr)
	if gvr.Resource != "configmaps" && gvr.Resource != "pods" {
		return r
	}
	return limitedResource{r, d.limits}
}

type limitedResource struct {
	dynamic.NamespaceableResourceInterface
	limits *[]int64
}

func (r limitedResource) Namespace(ns string) dynamic.ResourceInterface {
	return limitedList{r.NamespaceableResourceInterface.Namespace(ns), r.limits}
}

type limitedList struct {
	dynamic.ResourceInterface
	limits *[]int64
}

func (l limitedList) List(ctx context.Context, opts metav1.ListOptions) (*unstructured.UnstructuredList, error) {
	*l.limits = append(*l.limits, opts.Limit)
	return l.ResourceInterface.List(ctx, opts)
}

func TestTools_ListReadsAreBounded(t *testing.T) {
	f := newFixture(t)
	model := askFixture(t, f,
		toolCall("list_resources", map[string]any{"cluster": "dev", "gvr": gvrArg("configmaps")}),
		toolCall("list_resources", map[string]any{"cluster": "dev", "gvr": gvrArg("pods")}),
	)
	// The fake dynamic client does not record the limit.
	var limits []int64
	conn, ok := f.core.clusters.Get("dev")
	require.True(t, ok)
	conn.Dynamic = limitRecorder{conn.Dynamic, &limits}
	pages := map[string]int{}
	f.clusters["dev"].dyn.PrependReactor("list", "*", func(a k8stesting.Action) (bool, runtime.Object, error) {
		resource := a.GetResource().Resource
		if resource != "configmaps" && resource != "pods" {
			return false, nil, nil
		}
		pages[resource]++
		// Small configmaps for ever; a pod that fills the result at once.
		item := configMap(fmt.Sprintf("o%d", pages[resource]), "default", "1")
		if resource == "pods" {
			item.SetLabels(map[string]string{"l": strings.Repeat("v ", 20<<10)})
		}
		list := &unstructured.UnstructuredList{Items: []unstructured.Unstructured{*item}}
		list.SetContinue("more")
		return true, list, nil
	})
	askThread(t, f, ask("dev"))
	got := model.results(t)
	require.Len(t, got, 2)
	assert.Equal(t, 1, pages["pods"], "read past the budget")
	assert.Equal(t, 10, pages["configmaps"], "the pages are bounded")
	require.Len(t, limits, 11)
	for _, limit := range limits {
		assert.EqualValues(t, 100, limit)
	}
	for _, res := range got {
		assert.Contains(t, res.Content, "there are more")
	}
}

func TestTools_EventReadsAreBounded(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "1"))
	model := askFixture(t, f,
		toolCall("get_events", map[string]any{"cluster": "dev", "namespace": "default"}),
		toolCall("get_events", map[string]any{"cluster": "dev", "gvr": gvrArg("configmaps"), "namespace": "default", "name": "cm1"}),
	)
	var limits []int64
	f.clusters["dev"].kube.PrependReactor("list", "events", func(a k8stesting.Action) (bool, runtime.Object, error) {
		limits = append(limits, a.(k8stesting.ListActionImpl).ListOptions.Limit)
		// Later pages hold newer events, and there is always another.
		n := len(limits)
		return true, &corev1.EventList{
			ListMeta: metav1.ListMeta{Continue: "more"},
			Items:    []corev1.Event{kubeEvent(fmt.Sprint("e", n), fmt.Sprintf("page %d.", n), int64(n))},
		}, nil
	})
	askThread(t, f, ask("dev"))
	got := model.results(t)
	require.Len(t, got, 2)
	assert.Equal(t, []int64{500, 500, 500, 500, 500, 500, 500, 500, 500, 500}, limits)
	for _, res := range got {
		assert.Contains(t, res.Content, "newest of the first 5 read")
	}
	assert.Less(t, strings.Index(got[0].Content, "page 5."), strings.Index(got[0].Content, "page 1."))
}

func TestStartAI_AskEmptyAnswer(t *testing.T) {
	f := newFixture(t)
	model := askFixture(t, f)
	model.script = func(int) []ai.Event { return []ai.Event{{Kind: ai.EventDone}} }
	events := runAIToEnd(t, f, ask("dev"))
	require.Empty(t, aiErrors(events))
	assert.Equal(t, "(no answer)", events[len(events)-1].Text)
}

func TestStartAI_AskAuditNamesWhatWasRead(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "1"))
	askFixture(t, f, getCall("ro", "configmaps", "cm1"))
	askThread(t, f, ask("dev", "ro"))
	entries := f.audit.all()
	require.Len(t, entries, 2)
	assert.Equal(t, "dev", entries[0].Cluster, "nothing read yet: the first in scope")
	assert.Equal(t, "ro", entries[1].Cluster)
}

// A label value is redacted while it has its lines, before it is quoted.
func TestTools_MetricLabelsRedactedBeforeQuoting(t *testing.T) {
	f := newFixture(t)
	p := newProm(t)
	p.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{"msg":"bad\nrequirepass hunter2"},"value":[1,"1"]}]}}`))
	})
	setSource(t, f, "dev", config.MetricsSource{Mode: "url", URL: p.URL})
	model := askFixture(t, f, toolCall("query_metrics", map[string]any{"cluster": "dev", "promql": "up"}))
	askThread(t, f, ask("dev"))
	got := model.results(t)
	require.Len(t, got, 1)
	assert.Contains(t, got[0].Content, "msg=")
	assert.NotContains(t, got[0].Content, "hunter2")
}

// Types discovery does not prefer, or cannot watch, are read all the same, with
// the verb the read needs.
func TestTools_AnyServedVersion(t *testing.T) {
	f := newFixture(t)
	disc := f.clusters["dev"].disc
	disc.add(&metav1.APIResourceList{GroupVersion: "metrics.k8s.io/v1beta1", APIResources: []metav1.APIResource{
		{Name: "pods", Kind: "PodMetrics", Namespaced: true, Verbs: []string{"get", "list"}},
	}})
	disc.older = []*metav1.APIResourceList{{GroupVersion: "autoscaling/v2", APIResources: []metav1.APIResource{
		{Name: "horizontalpodautoscalers", Kind: "HorizontalPodAutoscaler", Namespaced: true, Verbs: lw},
		{Name: "horizontalpodautoscalers/status", Kind: "HorizontalPodAutoscaler", Namespaced: true, Verbs: lw},
	}}, {GroupVersion: "policy/v1", APIResources: []metav1.APIResource{
		{Name: "poddisruptionbudgets", Kind: "PodDisruptionBudget", Namespaced: true, Verbs: []string{"list"}},
	}}}
	_, err := f.clusters["dev"].dyn.Resource(podMetricsGVR).Namespace("default").Create(context.Background(),
		object("metrics.k8s.io/v1beta1", "PodMetrics", "default", "web", nil), metav1.CreateOptions{})
	require.NoError(t, err)

	gvr := func(group, version, resource string) map[string]any {
		return map[string]any{"group": group, "version": version, "resource": resource}
	}
	call := func(name string, g map[string]any, object string) ai.Event {
		return toolCall(name, map[string]any{"cluster": "dev", "gvr": g, "namespace": "default", "name": object})
	}
	metricsPods := gvr("metrics.k8s.io", "v1beta1", "pods")
	pdbs := gvr("policy", "v1", "poddisruptionbudgets")
	model := askFixture(t, f,
		call("get_resource", metricsPods, "web"), call("list_resources", metricsPods, ""),
		call("list_resources", gvr("autoscaling", "v2", "horizontalpodautoscalers"), ""),
		call("list_resources", pdbs, ""), call("get_resource", pdbs, "x"),
	)
	askThread(t, f, ask("dev"))
	got := model.results(t)
	require.Len(t, got, 5)
	for _, res := range got[:4] {
		assert.False(t, res.IsError, res.Content)
	}
	assert.Contains(t, got[0].Content, "name: web")
	assert.Contains(t, got[1].Content, "name: web")
	assert.Contains(t, got[4].Content, "serves no resource type", "get is not among its verbs")
}

// A cluster switched off during a question, and never read, is not named again.
func TestTools_ScopeFollowsPolicy(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "1"))
	model := askFixture(t, f, getCall("dev", "configmaps", "cm1"))
	f.clusters["dev"].dyn.PrependReactor("get", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		tags := f.core.tags("ro")
		tags.AIPolicy = config.AIPolicyOff
		require.NoError(t, f.core.SetClusterTags(context.Background(), "ro", tags))
		return false, nil, nil
	})
	askThread(t, f, ask("dev", "ro"))
	reqs := model.requests()
	require.Len(t, reqs, 2)
	assert.True(t, strings.HasSuffix(reqs[0].System, "Clusters in scope: dev, ro"), reqs[0].System)
	assert.True(t, strings.HasSuffix(reqs[1].System, "Clusters in scope: dev"), reqs[1].System)
}

// A follow-up does not make a thread hold a cluster it only offered.
func TestStartAI_AskFollowUpHoldsOnlyWhatWasRead(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "1"))
	askFixture(t, f, getCall("dev", "configmaps", "cm1"))
	thread := askThread(t, f, ask("dev", "ro"))
	askThread(t, f, followUp(thread, "dev", "ro"))
	setPolicy(t, f, "ro", config.AIPolicyOff)
	askThread(t, f, followUp(thread, "dev"))
}
