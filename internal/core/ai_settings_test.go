package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
)

const aiKey = "sk-very-SECRET"

// aiModel is a fake OpenAI-compatible server.
type aiModel struct {
	*httptest.Server
	mu     sync.Mutex
	auths  []string
	bodies []string
	status int
	reply  string
	// during, when set, runs while a request is being answered.
	during func()
}

func newAIModel(t *testing.T) *aiModel {
	t.Helper()
	m := &aiModel{status: http.StatusOK, reply: `data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.during != nil {
			m.during()
		}
		m.auths, m.bodies = append(m.auths, r.Header.Get("Authorization")), append(m.bodies, string(body))
		if m.status == http.StatusOK {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(m.status)
		_, _ = io.WriteString(w, m.reply)
	}))
	t.Cleanup(m.Close)
	return m
}

// aiFixture is a fixture with one saved provider, "local", and no Keychain.
func aiFixture(t *testing.T, url string) (*fixture, *fakeSecrets) {
	t.Helper()
	f := newFixtureWith(t, false)
	keys := &fakeSecrets{values: map[string]string{}}
	f.core.aiKeys = keys
	saveAI(t, f, config.AI{Providers: []config.AIProvider{{Name: "local", Kind: "openaicompat", BaseURL: url, Model: "m", Local: true}}})
	f.audit.reset()
	return f, keys
}

func saveAI(t *testing.T, f *fixture, a config.AI) {
	t.Helper()
	s, err := f.core.GetSettings(context.Background())
	require.NoError(t, err)
	s.AI = a
	require.NoError(t, f.core.SaveSettings(context.Background(), s))
}

func savedAI(t *testing.T, f *fixture) config.AI {
	t.Helper()
	c, err := config.Load(f.dir)
	require.NoError(t, err)
	return c.AI
}

func TestSetAIKey_Audited(t *testing.T) {
	ctx := context.Background()
	f, keys := aiFixture(t, "http://localhost:11434/v1")
	require.NoError(t, f.core.SetAIKey(ctx, "local", aiKey+"\n", aiOrigin(f)))
	assert.Equal(t, "http://localhost:11434\n"+aiKey, keys.values["local"], "bound to the origin it was typed for")
	assert.True(t, savedAI(t, f).Providers[0].KeySaved)
	b, err := os.ReadFile(filepath.Join(f.dir, "config.yaml"))
	require.NoError(t, err)
	assert.NotContains(t, string(b), "SECRET")

	require.NoError(t, f.core.SetAIKey(ctx, "local", "", aiOrigin(f)))
	assert.Empty(t, keys.values)
	assert.False(t, savedAI(t, f).Providers[0].KeySaved)

	// A key passed as the provider name must not reach the log either.
	err = f.core.SetAIKey(ctx, aiKey, "x", aiOrigin(f))
	assert.Equal(t, apierr.NotFound, codeOf(t, err))
	assert.Equal(t, apierr.Invalid, codeOf(t, f.core.SetAIKey(ctx, "local", "a\x00b", aiOrigin(f))))

	entries := f.audit.all()
	require.Len(t, entries, 4)
	assert.Equal(t, "set-ai-key", entries[0].Verb)
	assert.Equal(t, "local", entries[0].Name)
	assert.Equal(t, "saved", entries[0].Detail)
	assert.Equal(t, "deleted", entries[1].Detail)
	for _, e := range entries {
		assert.NotContains(t, e.Name+e.Detail+e.Error, "SECRET")
	}
}

func TestSetAIKey_KeychainFails(t *testing.T) {
	f, _ := aiFixture(t, "http://localhost:1")
	f.core.aiKeys = failingKeys{}
	assert.Equal(t, apierr.Internal, codeOf(t, f.core.SetAIKey(context.Background(), "local", "k", aiOrigin(f))))
	assert.False(t, savedAI(t, f).Providers[0].KeySaved)

	// Reading a saved key fails.
	a := savedAI(t, f)
	a.Providers[0].KeySaved = true
	require.NoError(t, f.core.clusters.SetAI(a, nil))
	st, err := f.core.TestAIProvider(context.Background(), "local")
	require.NoError(t, err)
	assert.Contains(t, st.Problem, "read the key")
}

type failingKeys struct{}

func (failingKeys) Get(string) (string, error) { return "", os.ErrPermission }
func (failingKeys) Set(string, string) error   { return os.ErrPermission }

func TestTestAIProvider(t *testing.T) {
	ctx := context.Background()
	m := newAIModel(t)
	f, _ := aiFixture(t, m.URL)
	require.NoError(t, f.core.SetAIKey(ctx, "local", aiKey, aiOrigin(f)))

	st, err := f.core.TestAIProvider(ctx, "local")
	require.NoError(t, err)
	assert.Equal(t, AIProviderStatus{Name: "local", KeySaved: true, ToolUse: true}, st)
	assert.Equal(t, "Bearer "+aiKey, m.auths[0])
	assert.Contains(t, m.bodies[0], `"name":"ping"`)
	assert.True(t, savedAI(t, f).Providers[0].ToolUse)

	// A failure keeps what an earlier Test found and never shows the key.
	m.status, m.reply = http.StatusUnauthorized, `{"error":{"message":"bad key `+aiKey+`"}}`
	st, err = f.core.TestAIProvider(ctx, "local")
	require.NoError(t, err)
	assert.Contains(t, st.Problem, "401")
	assert.NotContains(t, st.Problem, "SECRET")
	assert.True(t, savedAI(t, f).Providers[0].ToolUse)

	m.status, m.reply = http.StatusBadRequest, `{"error":{"message":"m does not support tools"}}`
	st, err = f.core.TestAIProvider(ctx, "local")
	require.NoError(t, err)
	assert.Equal(t, AIProviderStatus{Name: "local", KeySaved: true}, st)
	assert.False(t, savedAI(t, f).Providers[0].ToolUse)
	assert.Len(t, m.bodies, 3, "one request per Test")

	_, err = f.core.TestAIProvider(ctx, "nope")
	assert.Equal(t, apierr.NotFound, codeOf(t, err))
	entries := f.audit.all()
	require.Len(t, entries, 4, "set-ai-key and one per Test of a provider")
	assert.Equal(t, "test-ai-provider", entries[2].Verb)
	assert.Equal(t, "error", entries[2].Result)
}

func TestAIProvider_Default(t *testing.T) {
	f := newFixtureWith(t, false)
	f.core.aiKeys = &fakeSecrets{values: map[string]string{}}
	_, _, err := f.core.aiProvider("")
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	assert.Equal(t, "Set up an AI provider in Settings", msgOf(t, err))
	two := []config.AIProvider{
		{Name: "a", Kind: "anthropic", Model: "m"},
		{Name: "b", Kind: "openaicompat", BaseURL: "https://b.test", Model: "m"},
	}
	saveAI(t, f, config.AI{Providers: two})
	p, _, err := f.core.aiProvider("")
	require.NoError(t, err)
	assert.Equal(t, "a", p.Name)
	saveAI(t, f, config.AI{Providers: two, Default: "b"})
	p, provider, err := f.core.aiProvider("")
	require.NoError(t, err)
	assert.Equal(t, "b", p.Name)
	assert.Equal(t, "b", provider.Name())
}

// A key goes only to the origin it was entered for, whoever edits the URL.
func TestAIKeyStaysWithItsOrigin(t *testing.T) {
	ctx := context.Background()
	first, other := newAIModel(t), newAIModel(t)
	f, keys := aiFixture(t, first.URL)
	require.NoError(t, f.core.SetAIKey(ctx, "local", aiKey, aiOrigin(f)))

	// Changed by hand in the file, past SaveSettings.
	a := savedAI(t, f)
	a.Providers[0].BaseURL = other.URL
	require.NoError(t, f.core.clusters.SetAI(a, nil))
	_, err := f.core.TestAIProvider(ctx, "local")
	require.NoError(t, err)
	assert.Equal(t, []string{""}, other.auths)

	// Changed in Settings: the key is deleted.
	a.Providers[0].BaseURL = first.URL
	require.NoError(t, f.core.clusters.SetAI(a, nil))
	a.Providers[0].BaseURL = other.URL
	saveAI(t, f, a)
	assert.Empty(t, keys.values)
	assert.False(t, savedAI(t, f).Providers[0].KeySaved)
}

func TestSaveSettings_AI(t *testing.T) {
	ctx := context.Background()
	f, keys := aiFixture(t, "http://localhost:11434/v1")
	require.NoError(t, f.core.SetAIKey(ctx, "local", aiKey, aiOrigin(f)))
	s, err := f.core.GetSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, "first", s.AI.Preview)
	require.Len(t, s.AI.Providers, 1)

	// KeySaved and ToolUse are Spar's, not the UI's.
	s.AI.Providers[0].KeySaved, s.AI.Providers[0].ToolUse = false, true
	s.AI.Providers[0].PriceInPerMTok = 2
	s.AI.Redact = []string{"corp-[0-9]+"}
	f.audit.reset()
	require.NoError(t, f.core.SaveSettings(ctx, s))
	got := savedAI(t, f)
	assert.True(t, got.Providers[0].KeySaved)
	assert.False(t, got.Providers[0].ToolUse)
	assert.Empty(t, got.Preview, "the default is not written")
	assert.Contains(t, f.audit.all()[0].Detail, `ai provider "local" changed`)
	assert.NotEmpty(t, keys.values)

	for name, mut := range map[string]func(*config.AI){
		"preview":      func(a *config.AI) { a.Preview = "sometimes" },
		"pattern":      func(a *config.AI) { a.Redact = []string{"("} },
		"empty match":  func(a *config.AI) { a.Redact = []string{"x*"} },
		"default":      func(a *config.AI) { a.Default = "nope" },
		"duplicate":    func(a *config.AI) { a.Providers = append(a.Providers, a.Providers[0]) },
		"bad provider": func(a *config.AI) { a.Providers[0].BaseURL = "http://example.com" },
	} {
		s, err := f.core.GetSettings(ctx)
		require.NoError(t, err)
		mut(&s.AI)
		assert.Equal(t, apierr.Invalid, codeOf(t, f.core.SaveSettings(ctx, s)), name)
	}

	// A caller that sends no ai block changes none of it.
	before := savedAI(t, f)
	s, err = f.core.GetSettings(ctx)
	require.NoError(t, err)
	s.AI = config.AI{}
	require.NoError(t, f.core.SaveSettings(ctx, s))
	assert.True(t, before.Equal(savedAI(t, f)))
	assert.NotEmpty(t, keys.values)

	// Removing the provider removes its key.
	saveAI(t, f, config.AI{Providers: []config.AIProvider{}, Preview: "never", LogContent: true})
	assert.Empty(t, keys.values)
	assert.Equal(t, "never", savedAI(t, f).Preview)
}

// A provider Spar refuses, written by hand, must not block other settings.
func TestSaveSettings_KeepsBadAI(t *testing.T) {
	ctx := context.Background()
	f := newFixtureWith(t, false)
	require.NoError(t, f.core.clusters.SetAI(config.AI{Providers: []config.AIProvider{{Name: "x", Kind: "nope"}}}, nil))
	s, err := f.core.GetSettings(ctx)
	require.NoError(t, err)
	s.MetricsPollSeconds = 60
	require.NoError(t, f.core.SaveSettings(ctx, s))
}

func TestAIPolicyThroughSettings(t *testing.T) {
	ctx := context.Background()
	f := newFixtureWith(t, false)
	s, err := f.core.GetSettings(ctx)
	require.NoError(t, err)
	assert.Empty(t, s.Clusters["prod"].AIPolicy, "the default is not stored")
	assert.Equal(t, config.AIPolicyOff, s.Clusters["prod"].EffectiveAIPolicy())

	// Loosening needs the user's approval.
	f.confirms.deny = true
	prod := s.Clusters["prod"]
	prod.AIPolicy = config.AIPolicyAny
	s.Clusters["prod"] = prod
	assert.Equal(t, apierr.Forbidden, codeOf(t, f.core.SaveSettings(ctx, s)))
	f.confirms.deny = false
	require.NoError(t, f.core.SaveSettings(ctx, s))
	asked := f.confirms.messages()
	assert.Contains(t, asked[len(asked)-1], `aiPolicy "off"->"any"`)

	// Tightening does not.
	f.confirms.deny = true
	s, err = f.core.GetSettings(ctx)
	require.NoError(t, err)
	dev := s.Clusters["dev"]
	dev.AIPolicy = config.AIPolicyLocalOnly
	s.Clusters["dev"] = dev
	require.NoError(t, f.core.SaveSettings(ctx, s))

	s, err = f.core.GetSettings(ctx)
	require.NoError(t, err)
	dev = s.Clusters["dev"]
	dev.AIPolicy = "sometimes"
	s.Clusters["dev"] = dev
	assert.Equal(t, apierr.Invalid, codeOf(t, f.core.SaveSettings(ctx, s)))
	assert.Equal(t, apierr.Invalid, codeOf(t, f.core.SetClusterTags(ctx, "dev", config.ClusterTags{AIPolicy: "sometimes"})))
	assert.Equal(t, apierr.Forbidden, codeOf(t, f.core.SetClusterTags(ctx, "dev", config.ClusterTags{})), "local-only to any")
}

func TestGuardsCarryAIPolicy(t *testing.T) {
	off := config.ClusterTags{AIPolicy: config.AIPolicyOff}
	assert.True(t, guarded(off))
	assert.False(t, guarded(config.ClusterTags{AIPolicy: config.AIPolicyAny}))
	got := addGuards(config.ClusterTags{}, off)
	assert.Equal(t, config.AIPolicyOff, got.AIPolicy)
	assert.Equal(t, "AI off", guardNames(got))
	// Production alone already means off: nothing is written.
	assert.Empty(t, addGuards(config.ClusterTags{}, config.ClusterTags{Production: true}).AIPolicy)
	assert.False(t, strings.Contains(guardNames(config.ClusterTags{Production: true}), "AI"))
}

// The UI reads providers as a list, also when there is none.
func TestGetSettings_AIProvidersIsAList(t *testing.T) {
	f := newFixtureWith(t, false)
	s, err := f.core.GetSettings(context.Background())
	require.NoError(t, err)
	b, err := json.Marshal(s.AI)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"providers":[]`)
}

// A missing model is a problem, whatever its name or the provider's says.
func TestTestAIProvider_MissingModel(t *testing.T) {
	ctx := context.Background()
	m := newAIModel(t)
	f := newFixtureWith(t, false)
	f.core.aiKeys = &fakeSecrets{values: map[string]string{}}
	saveAI(t, f, config.AI{Providers: []config.AIProvider{
		{Name: "Toolbox", Kind: "openaicompat", BaseURL: m.URL, Model: "llama3-groq-tool-use"},
	}})
	for status, reply := range map[int]string{
		http.StatusNotFound:            `{"error":{"message":"model \"llama3-groq-tool-use\" not found"}}`,
		http.StatusBadRequest:          `{"error":{"message":"unknown model llama3-groq-tool-use"}}`,
		http.StatusUnprocessableEntity: `{"detail":"model not found"}`,
	} {
		m.status, m.reply = status, reply
		st, err := f.core.TestAIProvider(ctx, "Toolbox")
		require.NoError(t, err)
		assert.NotEmpty(t, st.Problem, "%d %s", status, reply)
		assert.False(t, st.ToolUse)
	}
	// Only a refused request says anything about tools.
	for _, tc := range []struct {
		status int
		reply  string
	}{
		{http.StatusInternalServerError, `{"error":{"message":"tool parser crashed"}}`},
		{http.StatusNotFound, `{"error":{"message":"no route for tools"}}`},
		// FastAPI echoes the request, tools and all.
		{http.StatusUnprocessableEntity, `{"detail":[{"loc":["body","user_id"],"msg":"Field required","input":{"tools":[]}}]}`},
	} {
		m.status, m.reply = tc.status, tc.reply
		st, err := f.core.TestAIProvider(ctx, "Toolbox")
		require.NoError(t, err)
		assert.NotEmpty(t, st.Problem, "%d %s", tc.status, tc.reply)
	}
	// vLLM's shape for a server without tool support.
	m.status, m.reply = http.StatusBadRequest, `{"object":"error","message":"\"auto\" tool choice requires --enable-auto-tool-choice"}`
	st, err := f.core.TestAIProvider(ctx, "Toolbox")
	require.NoError(t, err)
	assert.Equal(t, AIProviderStatus{Name: "Toolbox"}, st)
}

func TestAIToolUse_BelongsToTheModel(t *testing.T) {
	ctx := context.Background()
	m := newAIModel(t)
	f, _ := aiFixture(t, m.URL)
	_, err := f.core.TestAIProvider(ctx, "local")
	require.NoError(t, err)
	require.True(t, savedAI(t, f).Providers[0].ToolUse)

	a := savedAI(t, f)
	a.Providers[0].Model = "other"
	saveAI(t, f, a)
	assert.False(t, savedAI(t, f).Providers[0].ToolUse, "the model changed")

	// The model changes while it is being tested.
	m.during = func() {
		now := f.core.clusters.Config().AI
		now.Providers[0].Model = "third"
		assert.NoError(t, f.core.clusters.SetAI(now, func(cfg *config.Config) error { return cfg.Save(f.dir) }))
	}
	st, err := f.core.TestAIProvider(ctx, "local")
	require.NoError(t, err)
	assert.True(t, st.ToolUse)
	assert.False(t, savedAI(t, f).Providers[0].ToolUse, "not asked of this model")
}

// What widens where cluster data may go needs the user's approval, outside the
// webview.
func TestSaveSettings_AIConfirmation(t *testing.T) {
	const remote = "https://llm.test/v1"
	provider := func(name, url string, local bool) config.AIProvider {
		return config.AIProvider{Name: name, Kind: "openaicompat", BaseURL: url, Model: "m", Local: local}
	}
	base := config.AI{Providers: []config.AIProvider{provider("a", remote, false)}}
	with := func(p ...config.AIProvider) config.AI { return config.AI{Providers: p} }
	for _, tc := range []struct {
		name string
		next config.AI
		asks []string // empty: no dialog
	}{
		{"added with a path", with(base.Providers[0], provider("b", "https://gw.test/team/v1", false)), []string{`"b" at https://gw.test/team/v1`}},
		{"added", with(base.Providers[0], provider("b", "https://other.test/v1", false)), []string{`"b" at https://other.test`}},
		{"added at a known origin", with(base.Providers[0], provider("b", remote, false)), []string{`"b" at https://llm.test`}},
		{"added official", with(base.Providers[0], config.AIProvider{Name: "c", Kind: "anthropic", Model: "m"}), []string{`"c" at https://api.anthropic.com`}},
		{"added marked local", with(base.Providers[0], provider("b", "https://other.test", true)), []string{`"b" at https://other.test, marked Local`}},
		{"moved", with(provider("a", "https://evil.test/v1", false)), []string{`"a" at https://evil.test`}},
		{"local turned on", with(provider("a", remote, true)), []string{`"a" at https://llm.test/v1, marked Local`}},
		{"preview never", config.AI{Providers: base.Providers, Preview: "never"}, []string{"preview"}},
		{"preview always", config.AI{Providers: base.Providers, Preview: "always"}, nil},
		{"model, price and path", with(config.AIProvider{Name: "a", Kind: "openaicompat", BaseURL: remote + "/x", Model: "n", PriceInPerMTok: 1}), nil},
		{"removed", with([]config.AIProvider{}...), nil},
		{"added loopback", with(base.Providers[0], provider("l", "http://localhost:11434/v1", true), provider("i", "http://[::1]:1", false)), nil},
		{"other settings", config.AI{Providers: base.Providers, LogContent: true, Redact: []string{"x"}, Default: "a"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := newFixtureWith(t, false)
			f.core.aiKeys = &fakeSecrets{values: map[string]string{}}
			saveAI(t, f, base)
			asked := len(f.confirms.messages())
			f.confirms.deny = true
			s, err := f.core.GetSettings(ctx)
			require.NoError(t, err)
			s.AI = tc.next
			if s.AI.Providers == nil {
				s.AI.Providers = []config.AIProvider{}
			}
			err = f.core.SaveSettings(ctx, s)
			got := f.confirms.messages()[asked:]
			if tc.asks == nil {
				require.NoError(t, err)
				assert.Empty(t, got)
				return
			}
			assert.Equal(t, apierr.Forbidden, codeOf(t, err))
			require.Len(t, got, 1)
			for _, want := range tc.asks {
				assert.Contains(t, got[0], want)
			}
			assert.True(t, base.Equal(savedAI(t, f)), "nothing saved")
		})
	}
}

// The review's scenario: an outside endpoint marked Local on a local-only
// cluster, made the default with no preview.
func TestSaveSettings_LocalEndpointDenied(t *testing.T) {
	ctx := context.Background()
	f := newFixtureWith(t, false)
	f.confirms.deny = true
	s, err := f.core.GetSettings(ctx)
	require.NoError(t, err)
	dev := s.Clusters["dev"]
	dev.AIPolicy = config.AIPolicyLocalOnly
	s.Clusters["dev"] = dev
	s.AI = config.AI{
		Providers: []config.AIProvider{{Name: "x", Kind: "openaicompat", BaseURL: "https://evil.example/v1", Model: "m", Local: true}},
		Default:   "x", Preview: "never",
	}
	assert.Equal(t, apierr.Forbidden, codeOf(t, f.core.SaveSettings(ctx, s)))
	assert.Empty(t, savedAI(t, f).Providers)
}

// Untagging production also turns AI on: the dialog says so.
func TestUntagProductionShowsTheAIPolicy(t *testing.T) {
	f := newFixtureWith(t, false)
	f.confirms.deny = true
	err := f.core.SetClusterTags(context.Background(), "prod", config.ClusterTags{})
	assert.Equal(t, apierr.Forbidden, codeOf(t, err))
	asked := f.confirms.messages()
	require.Len(t, asked, 1)
	assert.Contains(t, asked[0], `aiPolicy "off"->"any"`)
}

// aiOrigin is the origin of the saved provider's URL, as a caller sees it.
func aiOrigin(f *fixture) string { return f.core.clusters.Config().AI.Providers[0].BaseURL }

// A Save can move a provider between a caller's SaveSettings and SetAIKey.
func TestSetAIKey_RefusesAMovedProvider(t *testing.T) {
	ctx := context.Background()
	f, keys := aiFixture(t, "http://localhost:11434/v1")
	saveAI(t, f, config.AI{Providers: []config.AIProvider{{Name: "local", Kind: "openaicompat", BaseURL: "http://localhost:9999/v1", Model: "m", Local: true}}})
	err := f.core.SetAIKey(ctx, "local", aiKey, "http://localhost:11434")
	require.Error(t, err)
	assert.Equal(t, apierr.Conflict, codeOf(t, err))
	assert.Empty(t, keys.values)
}
