package ai

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
)

const testKey = "sk-test-SECRET123"

// replayed serves the recorded exchange testdata/<name>.http and keeps what it
// was asked.
type replayed struct {
	*httptest.Server
	mu     sync.Mutex
	paths  []string
	bodies []string
	header http.Header
}

func replay(t *testing.T, name string) *replayed {
	t.Helper()
	recorded, err := os.ReadFile(filepath.Join("testdata", name+".http"))
	require.NoError(t, err)
	r := &replayed{}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.paths, r.bodies, r.header = append(r.paths, req.URL.Path), append(r.bodies, string(body)), req.Header.Clone()
		r.mu.Unlock()
		res, err := http.ReadResponse(bufio.NewReader(strings.NewReader(string(recorded))), req)
		if !assert.NoError(t, err) {
			return
		}
		defer func() { _ = res.Body.Close() }()
		w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
		w.WriteHeader(res.StatusCode)
		_, _ = io.Copy(w, res.Body)
	}))
	t.Cleanup(r.Close)
	return r
}

var testRequest = ChatRequest{
	System: "You are Spar.",
	Messages: []Message{
		{Role: RoleUser, Text: "why?"},
		{Role: RoleAssistant, Text: "Looking.", ToolCalls: []ToolCall{{ID: "t1", Name: "get_logs", Args: json.RawMessage(`{"tail":1}`)}}},
		{Role: RoleTool, ToolResult: &ToolResult{CallID: "t1", Content: "boom", IsError: true}},
	},
	Tools: []ToolDef{
		{Name: "get_logs", Description: "Read logs", Schema: json.RawMessage(`{"type":"object","properties":{"tail":{"type":"integer"}},"required":["tail"]}`)},
		{Name: "ping"},
	},
	MaxTokens: 100,
}

func stream(t *testing.T, kind, url string) []Event {
	t.Helper()
	p, err := New(config.AIProvider{Name: "p", Kind: kind, BaseURL: url, Model: "m-test"}, testKey)
	require.NoError(t, err)
	ch, err := p.Stream(context.Background(), testRequest)
	require.NoError(t, err)
	var out []Event
	for e := range ch {
		out = append(out, e)
	}
	return out
}

func assertStream(t *testing.T, got []Event, callID string) {
	t.Helper()
	require.Len(t, got, 5, "%+v", got)
	assert.Equal(t, Event{Kind: EventText, Text: "The pod "}, got[0])
	assert.Equal(t, Event{Kind: EventText, Text: "is crashing."}, got[1])
	assert.Equal(t, EventToolCall, got[2].Kind)
	require.NotNil(t, got[2].Call)
	assert.Equal(t, callID, got[2].Call.ID)
	assert.Equal(t, "get_logs", got[2].Call.Name)
	assert.JSONEq(t, `{"tail":50}`, string(got[2].Call.Args))
	assert.Equal(t, Event{Kind: EventUsage, Usage: &Usage{InputTokens: 25, OutputTokens: 17}}, got[3])
	assert.Equal(t, Event{Kind: EventDone}, got[4])
}

// hasAll asserts that the JSON body sent to the provider carries each part.
func hasAll(t *testing.T, body string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		assert.Contains(t, body, p)
	}
}

func TestAnthropic_StreamRecorded(t *testing.T) {
	// The SDK's environment defaults must not apply: the key and the address
	// are the configured ones only.
	t.Setenv("ANTHROPIC_API_KEY", "env-key")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "env-token")
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:1")
	srv := replay(t, "anthropic_stream")
	assertStream(t, stream(t, KindAnthropic, srv.URL), "toolu_1")
	assert.Equal(t, []string{"/v1/messages"}, srv.paths)
	assert.Equal(t, testKey, srv.header.Get("X-Api-Key"))
	assert.Empty(t, srv.header.Get("Authorization"))
	hasAll(t, srv.bodies[0], `"model":"m-test"`, `"max_tokens":100`, `"stream":true`, "You are Spar.",
		`"tool_use"`, `"tool_result"`, `"tool_use_id":"t1"`, `"is_error":true`, `"required":["tail"]`, `"name":"ping"`)
}

func TestOpenAICompat_StreamRecorded(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "env-key")
	t.Setenv("OPENAI_BASE_URL", "http://127.0.0.1:1")
	t.Setenv("OPENAI_ORG_ID", "env-org")
	srv := replay(t, "openai_stream")
	assertStream(t, stream(t, KindOpenAICompat, srv.URL+"/v1"), "call_1")
	assert.Equal(t, []string{"/v1/chat/completions"}, srv.paths)
	assert.Equal(t, "Bearer "+testKey, srv.header.Get("Authorization"))
	assert.Empty(t, srv.header.Get("Openai-Organization"))
	hasAll(t, srv.bodies[0], `"model":"m-test"`, `"max_tokens":100`, `"include_usage":true`, `"role":"system"`,
		`"tool_calls"`, `"tool_call_id":"t1"`, "error: boom", `"required":["tail"]`, `"name":"ping"`)
}

func TestOpenAICompat_NoKeyNoHeader(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "env-key")
	srv := replay(t, "openai_stream")
	p, err := New(config.AIProvider{Name: "p", Kind: KindOpenAICompat, BaseURL: srv.URL, Model: "m"}, "")
	require.NoError(t, err)
	ch, err := p.Stream(context.Background(), testRequest)
	require.NoError(t, err)
	for range ch {
	}
	assert.Empty(t, srv.header.Get("Authorization"))
}

func TestProvider_Errors(t *testing.T) {
	for _, tc := range []struct {
		name, kind, fixture string
		code                apierr.Code
		message             string
	}{
		{"claude 401", KindAnthropic, "anthropic_401", apierr.Forbidden, "p: 401 Unauthorized: invalid x-api-key: [REDACTED]"},
		{"claude 429", KindAnthropic, "anthropic_429", apierr.Unreachable, "p: 429 Too Many Requests: Rate limit reached"},
		{"claude 500", KindAnthropic, "anthropic_500", apierr.Unreachable, "p: 500 Internal Server Error: Internal server error"},
		{"claude cut", KindAnthropic, "anthropic_cut", apierr.Unreachable, "p: the reply stopped before it was complete"},
		{"claude stream error", KindAnthropic, "anthropic_overloaded", apierr.Unreachable, "Overloaded"},
		{"openai 401", KindOpenAICompat, "openai_401", apierr.Forbidden, "p: 401 Unauthorized: invalid API key: [REDACTED]"},
		{"openai 429", KindOpenAICompat, "openai_429", apierr.Unreachable, "p: 429 Too Many Requests: Rate limit reached"},
		{"openai 500", KindOpenAICompat, "openai_500", apierr.Unreachable, "p: 500 Internal Server Error: Internal server error"},
		{"openai cut", KindOpenAICompat, "openai_cut", apierr.Unreachable, "p: the reply stopped before it was complete"},
		{"openai 400", KindOpenAICompat, "openai_no_tools", apierr.Invalid, "does not support tools"},
		{"openai string error", KindOpenAICompat, "openai_string_error", apierr.Forbidden, "p: 401 Unauthorized: bad key"},
		{"openai vllm", KindOpenAICompat, "openai_vllm", apierr.Invalid, `p: 400 Bad Request: "auto" tool choice requires`},
		{"openai detail", KindOpenAICompat, "openai_detail", apierr.Invalid, "p: 422 Unprocessable Entity: field required: model"},
		{"openai plain", KindOpenAICompat, "openai_plain", apierr.Invalid, "p: 400 Bad Request: no such route"},
		{"openai html", KindOpenAICompat, "openai_html", apierr.Unreachable, "p: 502 Bad Gateway"},
		{"claude string error", KindAnthropic, "anthropic_string_error", apierr.Forbidden, "p: 401 Unauthorized: bad key"},
		{"claude stream auth", KindAnthropic, "anthropic_stream_auth", apierr.Forbidden, "p: nope"},
		{"claude stream invalid", KindAnthropic, "anthropic_stream_invalid", apierr.Invalid, "p: nope"},
		{"claude stream rate", KindAnthropic, "anthropic_stream_rate", apierr.Unreachable, "p: nope"},
		{"claude stream unknown", KindAnthropic, "anthropic_stream_new", apierr.Unreachable, "p: nope"},
		{"openai stream invalid", KindOpenAICompat, "openai_stream_invalid", apierr.Invalid, "p: nope"},
		{"openai stream unprocessable", KindOpenAICompat, "openai_stream_unprocessable", apierr.Invalid, "p: nope"},
		{"openai stream auth", KindOpenAICompat, "openai_stream_auth", apierr.Forbidden, "p: nope"},
		{"openai stream forbidden", KindOpenAICompat, "openai_stream_forbidden", apierr.Forbidden, "p: nope"},
		{"openai stream rate", KindOpenAICompat, "openai_stream_rate", apierr.Unreachable, "p: nope"},
		{"openai stream server", KindOpenAICompat, "openai_stream_server", apierr.Unreachable, "p: nope"},
		{"openai stream type", KindOpenAICompat, "openai_stream_type", apierr.Invalid, "p: nope"},
		{"openai stream unknown", KindOpenAICompat, "openai_stream_unknown", apierr.Unreachable, "p: nope"},
		{"openai pydantic", KindOpenAICompat, "openai_pydantic", apierr.Invalid, "p: 422 Unprocessable Entity: body.user_id: Field required; body.n.0: Input should be a valid integer"},
		{"openai detail object", KindOpenAICompat, "openai_detail_object", apierr.Invalid, "p: 422 Unprocessable Entity: no such route"},
		{"openai cut body", KindOpenAICompat, "openai_cut_body", apierr.Invalid, "p: 400 Bad Request"},
		{"openai bad tool arguments", KindOpenAICompat, "openai_badargs", apierr.Unreachable, "p: the reply stopped before it was complete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := replay(t, tc.fixture)
			got := stream(t, tc.kind, srv.URL)
			require.NotEmpty(t, got)
			last := got[len(got)-1]
			assert.Equal(t, EventError, last.Kind)
			for _, e := range got[:len(got)-1] {
				assert.Equal(t, EventText, e.Kind)
			}
			ae := apierr.As(last.Err)
			assert.Equal(t, tc.code, ae.Code)
			assert.Contains(t, ae.Message, tc.message)
			assert.NotContains(t, ae.Message, testKey)
			assert.NotContains(t, ae.Message, "<html>")
			assert.NotContains(t, ae.Message, "200 OK")
			assert.NotContains(t, ae.Message, "{")
			assert.Len(t, srv.paths, 1, "no retry")
		})
	}
}

func TestProvider_Unreachable(t *testing.T) {
	for _, kind := range []string{KindAnthropic, KindOpenAICompat} {
		got := stream(t, kind, "http://127.0.0.1:1")
		require.Len(t, got, 1)
		assert.Equal(t, apierr.Unreachable, apierr.As(got[0].Err).Code)
	}
}

// A redirect would carry the key and the request elsewhere.
func TestProvider_NoRedirect(t *testing.T) {
	var followed bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed = true }))
	defer elsewhere.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	for _, kind := range []string{KindAnthropic, KindOpenAICompat} {
		got := stream(t, kind, srv.URL)
		assert.Equal(t, EventError, got[len(got)-1].Kind)
	}
	assert.False(t, followed)
}

func TestProvider_CancelClosesTheStream(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()
	p, err := New(config.AIProvider{Name: "p", Kind: KindOpenAICompat, BaseURL: srv.URL, Model: "m"}, "")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := p.Stream(ctx, testRequest)
	require.NoError(t, err)
	<-started
	cancel()
	for range ch { // must end
	}
}

func TestStream_RejectsBadInput(t *testing.T) {
	for _, kind := range []string{KindAnthropic, KindOpenAICompat} {
		p, err := New(config.AIProvider{Name: "p", Kind: kind, BaseURL: "http://localhost:1", Model: "m"}, "")
		require.NoError(t, err)
		for _, req := range []ChatRequest{
			{Messages: []Message{{Role: "system", Text: "x"}}},
			{Messages: []Message{{Role: RoleTool}}},
			{Tools: []ToolDef{{Name: "x", Schema: json.RawMessage(`[`)}}},
			{Tools: []ToolDef{{Name: "x", Schema: json.RawMessage(`null`)}}},
		} {
			_, err := p.Stream(context.Background(), req)
			assert.Equal(t, apierr.Invalid, apierr.As(err).Code, "%s %+v", kind, req)
		}
	}
}

func TestNew_RejectsPlainHTTP(t *testing.T) {
	ok := config.AIProvider{Name: "p", Kind: KindOpenAICompat, Model: "m"}
	for url, want := range map[string]bool{
		"http://localhost:11434/v1":      true,
		"http://127.0.0.1:8080/v1":       true,
		"http://[::1]:8080/v1":           true,
		"https://api.openai.com/v1":      true,
		"http://example.com/v1":          false,
		"http://localhost.example.com":   false,
		"http://10.0.0.1/v1":             false,
		"ftp://localhost/v1":             false,
		"https://user:pw@example.com/v1": false,
		"https://example.com/v1?key=x":   false,
		"https://example.com/v1#x":       false,
		"https://:443/v1":                false,
		"https://api.\u043epenai.com/v1": false,
		"":                               false,
		"://":                            false,
	} {
		p := ok
		p.BaseURL = url
		_, err := New(p, "")
		assert.Equal(t, want, err == nil, "%q: %v", url, err)
	}
}

func TestValidate(t *testing.T) {
	ok := config.AIProvider{Name: "Claude", Kind: KindAnthropic, Model: "claude-x"}
	require.NoError(t, Validate(ok))
	for name, mut := range map[string]func(*config.AIProvider){
		"no name":        func(p *config.AIProvider) { p.Name = " " },
		"long name":      func(p *config.AIProvider) { p.Name = strings.Repeat("a", 65) },
		"control char":   func(p *config.AIProvider) { p.Name = "a\nb" },
		"kind":           func(p *config.AIProvider) { p.Kind = "gemini" },
		"no model":       func(p *config.AIProvider) { p.Model = "" },
		"context window": func(p *config.AIProvider) { p.ContextWindow = -1 },
		"price":          func(p *config.AIProvider) { p.PriceInPerMTok = -1 },
	} {
		p := ok
		mut(&p)
		assert.Equal(t, apierr.Invalid, apierr.As(Validate(p)).Code, name)
	}
}

func TestCapabilities(t *testing.T) {
	for _, tc := range []struct {
		p    config.AIProvider
		want Caps
	}{
		{config.AIProvider{Kind: KindAnthropic, Model: "m", ToolUse: true}, Caps{ToolUse: true, ContextWindow: 200_000}},
		{config.AIProvider{Kind: KindOpenAICompat, BaseURL: "https://x.test", Model: "m"}, Caps{ContextWindow: 128_000}},
		{config.AIProvider{Kind: KindOpenAICompat, BaseURL: "http://localhost", Model: "m", Local: true}, Caps{ContextWindow: 8_192, Local: true}},
		{config.AIProvider{Kind: KindOpenAICompat, BaseURL: "http://localhost", Model: "m", Local: true, ContextWindow: 32_000}, Caps{ContextWindow: 32_000, Local: true}},
	} {
		tc.p.Name = "p"
		p, err := New(tc.p, "")
		require.NoError(t, err)
		assert.Equal(t, "p", p.Name())
		assert.Equal(t, tc.want, p.Capabilities())
	}
}

func TestBaseURL(t *testing.T) {
	for url, want := range map[string]string{
		"https://x.test/v1":       "https://x.test",
		"https://x.test/v1/":      "https://x.test",
		"https://x.test/claude/":  "https://x.test/claude",
		"https://x.test/v1/proxy": "https://x.test/v1/proxy",
	} {
		assert.Equal(t, want, BaseURL(config.AIProvider{Kind: KindAnthropic, BaseURL: url}), url)
	}
	assert.Equal(t, "https://x.test/v1", BaseURL(config.AIProvider{Kind: KindOpenAICompat, BaseURL: "https://x.test/v1"}))
	assert.Equal(t, "https://api.anthropic.com", BaseURL(config.AIProvider{Kind: KindAnthropic}))
	assert.Equal(t, "https://x.test", BaseURL(config.AIProvider{Kind: KindAnthropic, BaseURL: "https://x.test"}))
	assert.Empty(t, BaseURL(config.AIProvider{Kind: KindOpenAICompat}))
}

// Calls arrive interleaved by index, and some servers number them all 0.
func TestOpenAICompat_ParallelToolCalls(t *testing.T) {
	for _, fixture := range []string{"openai_parallel", "openai_sameindex"} {
		srv := replay(t, fixture)
		got := stream(t, KindOpenAICompat, srv.URL)
		require.Len(t, got, 3, "%s %+v", fixture, got)
		for i, want := range []ToolCall{{ID: "a", Name: "one"}, {ID: "b", Name: "two"}} {
			require.NotNil(t, got[i].Call, fixture)
			assert.Equal(t, want.ID, got[i].Call.ID, fixture)
			assert.Equal(t, want.Name, got[i].Call.Name, fixture)
			assert.JSONEq(t, fmt.Sprintf(`{"n":%d}`, i+1), string(got[i].Call.Args), fixture)
		}
	}
}

func TestOpenAICompat_FragmentedToolName(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"get_"}}]}}]}

data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"name":"logs","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}

data: [DONE]

`)
	}))
	t.Cleanup(srv.Close)
	got := stream(t, KindOpenAICompat, srv.URL)
	require.Len(t, got, 2, "%+v", got)
	require.NotNil(t, got[0].Call)
	assert.Equal(t, "get_logs", got[0].Call.Name)
}

// OpenAI's newer models refuse max_tokens; other servers know only it.
func TestOpenAICompat_MaxTokensField(t *testing.T) {
	for url, want := range map[string]string{"https://api.openai.com/v1": "max_completion_tokens", "https://x.test/v1": "max_tokens"} {
		p, err := New(config.AIProvider{Name: "p", Kind: KindOpenAICompat, BaseURL: url, Model: "m"}, "")
		require.NoError(t, err)
		params, err := p.(*openaiCompat).params(ChatRequest{MaxTokens: 7})
		require.NoError(t, err)
		b, err := json.Marshal(params)
		require.NoError(t, err)
		assert.Contains(t, string(b), `"`+want+`":7`, url)
		assert.Equal(t, 1, strings.Count(string(b), "_tokens\":7"), url)
	}
}

func TestAnthropic_UsageCountsCachedTokens(t *testing.T) {
	srv := replay(t, "anthropic_cache")
	got := stream(t, KindAnthropic, srv.URL)
	assert.Equal(t, &Usage{InputTokens: 37, OutputTokens: 17}, got[len(got)-2].Usage)
}

// The connection is released when the reply ends, even if the server keeps it
// open.
func TestProvider_ClosesTheStream(t *testing.T) {
	for kind, fixture := range map[string]string{KindAnthropic: "anthropic_stream", KindOpenAICompat: "openai_stream"} {
		recorded, err := os.ReadFile(filepath.Join("testdata", fixture+".http"))
		require.NoError(t, err)
		_, body, _ := strings.Cut(string(recorded), "\n\n")
		closed := make(chan struct{})
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, body+"\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				close(closed)
			case <-release:
			}
		}))
		got := stream(t, kind, srv.URL)
		assert.Equal(t, EventDone, got[len(got)-1].Kind, kind)
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Errorf("%s: the stream was left open", kind)
		}
		close(release)
		srv.Close()
	}
}

// A reader that stops reading must not keep the producer once ctx is done.
func TestEmitter_SendStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	run(ctx, func(e emitter) {
		defer close(done)
		e.send(Event{Kind: EventText})
	})
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("send did not return")
	}
}
