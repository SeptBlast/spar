package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/ai"
	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/stream"
)

// scriptedAI is a provider that replies with events, and records what it got.
type scriptedAI struct {
	mu     sync.Mutex
	local  bool
	events []ai.Event
	reqs   []ai.ChatRequest
	// hang keeps the stream open until it is cancelled; cancelled closes then.
	hang      bool
	cancelled chan struct{}
	// window is the context window, 100k when zero; during runs in Stream.
	window int
	during func()
}

func (s *scriptedAI) Name() string { return "p" }
func (s *scriptedAI) Capabilities() ai.Caps {
	window := s.window
	if window == 0 {
		window = 100_000
	}
	return ai.Caps{ContextWindow: window, Local: s.local}
}

func (s *scriptedAI) Stream(ctx context.Context, req ai.ChatRequest) (<-chan ai.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, req)
	if s.during != nil {
		s.during()
	}
	ch := make(chan ai.Event, len(s.events))
	for _, ev := range s.events {
		ch <- ev
	}
	if !s.hang {
		close(ch)
		return ch, nil
	}
	go func() {
		<-ctx.Done()
		close(s.cancelled)
		close(ch)
	}()
	return ch, nil
}

func (s *scriptedAI) requests() []ai.ChatRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reqs
}

func textReply(text string) []ai.Event {
	return []ai.Event{
		{Kind: ai.EventText, Text: text},
		{Kind: ai.EventUsage, Usage: &ai.Usage{InputTokens: 120, OutputTokens: 30}},
		{Kind: ai.EventDone},
	}
}

var aiRef = stream.ObjectRef{Cluster: "dev", GVR: cmGVR, Namespace: "default", Name: "cm1"}

// diagnoseFixture is a fixture with a ConfigMap and the provider "p".
func diagnoseFixture(t *testing.T, local bool) (*fixture, *scriptedAI) {
	t.Helper()
	f := newFixture(t, configMap("cm1", "default", "1"))
	f.core.aiKeys = &fakeSecrets{values: map[string]string{}}
	model := &scriptedAI{local: local, events: textReply("All fine."), cancelled: make(chan struct{})}
	f.core.newAI = func(config.AIProvider, string) (ai.Provider, error) { return model, nil }
	saveAI(t, f, config.AI{Providers: []config.AIProvider{{Name: "p", Kind: "openaicompat", BaseURL: "http://localhost:1/v1", Model: "m", Local: local}}})
	f.audit.reset()
	return f, model
}

func diagnose(ref stream.ObjectRef) AIRequest {
	return AIRequest{Feature: "diagnose", Object: &ref}
}

// runAIToEnd starts req and returns its events once the session closed.
func runAIToEnd(t *testing.T, f *fixture, req AIRequest) []AIEvent {
	t.Helper()
	id, err := f.core.StartAI(context.Background(), req)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, ok := f.events.find(func(e event.Event) bool { return e.Type == "session-closed" && e.SessionID == id })
		return ok
	}, 30*time.Second, time.Millisecond) // completion wait; large redactions are slow under -race on CI
	f.events.mu.Lock()
	defer f.events.mu.Unlock()
	var out []AIEvent
	for _, e := range f.events.evs {
		if e.Type == "session-data" && e.SessionID == id {
			out = append(out, e.AI.(AIEvent))
		}
	}
	return out
}

func setPolicy(t *testing.T, f *fixture, id, policy string) {
	t.Helper()
	tags := f.core.tags(id)
	tags.AIPolicy = policy
	require.NoError(t, f.core.SetClusterTags(context.Background(), id, tags))
	f.audit.reset()
}

func TestStartAI_PolicyOff(t *testing.T) {
	ctx := context.Background()
	f, model := diagnoseFixture(t, false)
	ref := aiRef
	ref.Cluster = "prod" // off by default on production
	for _, call := range []func() error{
		func() error { _, err := f.core.StartAI(ctx, diagnose(ref)); return err },
		func() error { _, err := f.core.PreviewAI(ctx, diagnose(ref)); return err },
	} {
		err := call()
		require.Error(t, err)
		assert.Equal(t, apierr.Forbidden, codeOf(t, err))
		assert.Equal(t, "AI is off for this cluster", msgOf(t, err))
	}
	assert.Empty(t, model.requests())

	// A thread started while allowed is refused once the cluster is off.
	events := runAIToEnd(t, f, diagnose(aiRef))
	thread := events[0].ThreadID
	require.NotEmpty(t, thread)
	setPolicy(t, f, "dev", config.AIPolicyOff)
	_, err := f.core.StartAI(ctx, AIRequest{Feature: "diagnose", ThreadID: thread, Text: "why?"})
	require.Error(t, err)
	assert.Equal(t, apierr.Forbidden, codeOf(t, err))
	assert.Len(t, model.requests(), 1)
}

func TestStartAI_PolicyChangeAfterPreview(t *testing.T) {
	ctx := context.Background()
	f, model := diagnoseFixture(t, false)
	_, err := f.core.PreviewAI(ctx, diagnose(aiRef))
	require.NoError(t, err)
	setPolicy(t, f, "dev", config.AIPolicyOff)
	_, err = f.core.StartAI(ctx, diagnose(aiRef))
	require.Error(t, err)
	assert.Empty(t, model.requests(), "what was previewed is not sent once refused")
}

func TestStartAI_LocalOnly(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	setPolicy(t, f, "dev", config.AIPolicyLocalOnly)
	_, err := f.core.StartAI(context.Background(), diagnose(aiRef))
	require.Error(t, err)
	assert.Equal(t, apierr.Forbidden, codeOf(t, err))
	assert.Empty(t, model.requests())

	f, model = diagnoseFixture(t, true)
	setPolicy(t, f, "dev", config.AIPolicyLocalOnly)
	runAIToEnd(t, f, diagnose(aiRef))
	assert.Len(t, model.requests(), 1)
}

func TestStartAI_NoProvider(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "1"))
	_, err := f.core.StartAI(context.Background(), diagnose(aiRef))
	require.Error(t, err)
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	assert.Equal(t, "Set up an AI provider in Settings", msgOf(t, err))
}

func TestStartAI_Invalid(t *testing.T) {
	ctx := context.Background()
	f, model := diagnoseFixture(t, false)
	other := aiRef
	other.Name = "other"
	thread := runAIToEnd(t, f, diagnose(aiRef))[0].ThreadID
	for name, req := range map[string]AIRequest{
		"feature":        {Feature: "nope", Object: &aiRef},
		"no object":      {Feature: "diagnose"},
		"unknown thread": {Feature: "diagnose", ThreadID: "gone"},
		"other object":   {Feature: "diagnose", ThreadID: thread, Object: &other},
		"provider":       {Feature: "diagnose", Object: &aiRef, Provider: "nope"},
	} {
		_, err := f.core.StartAI(ctx, req)
		assert.Error(t, err, name)
	}
	// A missing object is found out inside the session.
	events := runAIToEnd(t, f, diagnose(other))
	last := events[len(events)-1]
	require.Equal(t, "error", last.Kind)
	assert.Equal(t, apierr.NotFound, last.Error.Code)
	assert.Len(t, model.requests(), 1)
}

func TestStartAI_FollowUp(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	thread := runAIToEnd(t, f, diagnose(aiRef))[0].ThreadID
	events := runAIToEnd(t, f, AIRequest{Feature: "diagnose", ThreadID: thread, Text: "and now?"})
	assert.Equal(t, thread, events[0].ThreadID)
	require.Len(t, model.requests(), 2)
	sent := model.requests()[1].Messages
	require.Len(t, sent, 3)
	assert.Equal(t, ai.Message{Role: ai.RoleAssistant, Text: "All fine."}, sent[1])
	assert.Equal(t, ai.Message{Role: ai.RoleUser, Text: "and now?"}, sent[2])
}

func TestPreviewAI_MatchesSentBody(t *testing.T) {
	ctx := context.Background()
	f, model := diagnoseFixture(t, false)
	preview, err := f.core.PreviewAI(ctx, diagnose(aiRef))
	require.NoError(t, err)
	assert.Empty(t, model.requests(), "a preview sends nothing")
	assert.Empty(t, f.audit.all())
	assert.Equal(t, "p", preview.Provider)
	assert.Positive(t, preview.Tokens)
	assert.Contains(t, preview.Body, "cluster-data")

	// The object changes before the user confirms: what was shown is sent.
	require.NoError(t, f.clusters["dev"].dyn.Tracker().Update(cmGVR.ToSchema(), configMap("cm1", "default", "2"), "default"))
	req := diagnose(aiRef)
	req.PreviewID = preview.PreviewID
	runAIToEnd(t, f, req)
	require.Len(t, model.requests(), 1)
	assert.Equal(t, preview.Body, ai.RequestBody(model.requests()[0]))
}

func TestPreviewAI_RedactPatterns(t *testing.T) {
	f, _ := diagnoseFixture(t, false)
	settings := savedAI(t, f)
	settings.Redact = []string{"cm1"}
	saveAI(t, f, settings)
	preview, err := f.core.PreviewAI(context.Background(), diagnose(aiRef))
	require.NoError(t, err)
	assert.NotContains(t, preview.Body, "cm1")
}

func TestStartAI_Audit(t *testing.T) {
	f, _ := diagnoseFixture(t, false)
	runAIToEnd(t, f, diagnose(aiRef))
	entries := f.audit.all()
	require.Len(t, entries, 1)
	e := entries[0]
	assert.Equal(t, []string{"ai", "dev", "default", "cm1", "configmaps", "p", "m", "diagnose", "ok"},
		[]string{e.Verb, e.Cluster, e.Namespace, e.Name, e.Resource, e.Provider, e.Model, e.Feature, e.Result})
	assert.Equal(t, 120, e.InputTokens)
	assert.Equal(t, 30, e.OutputTokens)
	line, err := json.Marshal(e)
	require.NoError(t, err)
	assert.NotContains(t, string(line), "All fine")
	assert.NotContains(t, string(line), "cluster-data")
	log := filepath.Join(f.dir, "ai-content.log")
	assert.NoFileExists(t, log, "no content unless asked")

	settings := savedAI(t, f)
	settings.LogContent = true
	saveAI(t, f, settings)
	f.audit.reset()
	runAIToEnd(t, f, diagnose(aiRef))
	assert.Len(t, f.audit.all(), 1)
	content, err := os.ReadFile(log)
	require.NoError(t, err)
	assert.Contains(t, string(content), "All fine.")
	assert.Contains(t, string(content), "cluster-data")
	info, err := os.Stat(log)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestStartAI_ProviderError(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	model.events = []ai.Event{{Kind: ai.EventError, Err: apierr.New(apierr.Forbidden, "p: 401 bad key")}}
	events := runAIToEnd(t, f, diagnose(aiRef))
	last := events[len(events)-1]
	require.Equal(t, "error", last.Kind)
	assert.Equal(t, "p: 401 bad key", last.Error.Message)
	assert.Len(t, model.requests(), 1, "no retry")
	require.Len(t, f.audit.all(), 1)
	assert.Equal(t, "error", f.audit.all()[0].Result)

	model.events = []ai.Event{{Kind: ai.EventText, Text: "half"}}
	events = runAIToEnd(t, f, diagnose(aiRef))
	assert.Equal(t, "error", events[len(events)-1].Kind, "a stream that stops half-way")
}

func TestStartAI_Answer(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	model.events = textReply("Look.\n```json\n" + `{"likelyCause":"c","evidence":[` +
		`{"text":"a","kind":"ConfigMap","name":"cm1"},{"text":"b","kind":"Nonsense","name":"x"}]}` + "\n```")
	events := runAIToEnd(t, f, diagnose(aiRef))
	last := events[len(events)-1]
	require.Equal(t, "answer", last.Kind)
	assert.Equal(t, "Look.", last.Text)
	assert.Equal(t, "c", last.Answer.LikelyCause)
	assert.Equal(t, []string{}, last.Answer.NextSteps)
	require.Len(t, last.Answer.Evidence, 2)
	assert.Equal(t, &aiRef, last.Answer.Evidence[0].Ref)
	assert.Nil(t, last.Answer.Evidence[1].Ref)
}

func TestStartAI_CancelStopsProvider(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	model.events, model.hang = nil, true
	id, err := f.core.StartAI(context.Background(), diagnose(aiRef))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(model.requests()) == 1 }, 5*time.Second, time.Millisecond)
	require.NoError(t, f.core.CloseSession(context.Background(), id))
	select {
	case <-model.cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("the provider was not cancelled")
	}
	require.Eventually(t, func() bool { return len(f.audit.all()) == 1 }, 5*time.Second, time.Millisecond)
}

func TestStartAI_ReadOnlyCluster(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	ref := aiRef
	ref.Cluster = "ro"
	runAIToEnd(t, f, diagnose(ref))
	assert.Len(t, model.requests(), 1)
}

func previewAs(t *testing.T, f *fixture, req AIRequest) AIRequest {
	t.Helper()
	p, err := f.core.PreviewAI(context.Background(), req)
	require.NoError(t, err)
	require.NotEmpty(t, p.PreviewID)
	req.PreviewID = p.PreviewID
	return req
}

func assertExpired(t *testing.T, f *fixture, req AIRequest) {
	t.Helper()
	_, err := f.core.StartAI(context.Background(), req)
	require.Error(t, err)
	assert.Equal(t, apierr.Conflict, codeOf(t, err))
	assert.Equal(t, "The preview expired: review it again", msgOf(t, err))
}

func TestStartAI_PreviewOfSomethingElse(t *testing.T) {
	change := map[string]func(t *testing.T, f *fixture, req *AIRequest){
		"object": func(_ *testing.T, _ *fixture, req *AIRequest) {
			other := aiRef
			other.Name = "cm2"
			req.Object = &other
		},
		"provider": func(_ *testing.T, _ *fixture, req *AIRequest) { req.Provider = "q" },
		"base URL": func(t *testing.T, f *fixture, _ *AIRequest) {
			s := savedAI(t, f)
			s.Providers[0].BaseURL = "http://localhost:2/v1"
			saveAI(t, f, s)
		},
		"model": func(t *testing.T, f *fixture, _ *AIRequest) {
			s := savedAI(t, f)
			s.Providers[0].Model = "other"
			saveAI(t, f, s)
		},
		"redact patterns": func(t *testing.T, f *fixture, _ *AIRequest) {
			s := savedAI(t, f)
			s.Redact = []string{"cm1"}
			saveAI(t, f, s)
		},
	}
	for name, mutate := range change {
		t.Run(name, func(t *testing.T) {
			f, model := diagnoseFixture(t, false)
			s := savedAI(t, f)
			q := s.Providers[0]
			q.Name = "q"
			s.Providers = append(s.Providers, q)
			saveAI(t, f, s)
			req := previewAs(t, f, diagnose(aiRef))
			mutate(t, f, &req)
			assertExpired(t, f, req)
			assert.Empty(t, model.requests())
		})
	}
}

func TestStartAI_PreviewSentOnce(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	req := previewAs(t, f, diagnose(aiRef))
	runAIToEnd(t, f, req)
	assertExpired(t, f, req)
	assert.Len(t, model.requests(), 1)
}

// A preview the user cancelled is never sent: the next one is built anew.
func TestStartAI_CancelledPreviewNeverSent(t *testing.T) {
	ctx := context.Background()
	f, model := diagnoseFixture(t, false)
	cancelled := previewAs(t, f, diagnose(aiRef))
	changed := configMap("cm1", "default", "2")
	changed.Object["data"] = map[string]any{"k": "newer"}
	require.NoError(t, f.clusters["dev"].dyn.Tracker().Update(cmGVR.ToSchema(), changed, "default"))

	again, err := f.core.PreviewAI(ctx, diagnose(aiRef))
	require.NoError(t, err)
	assert.NotEqual(t, cancelled.PreviewID, again.PreviewID)
	assert.Contains(t, again.Body, "newer")
	runAIToEnd(t, f, diagnose(aiRef))
	require.Len(t, model.requests(), 1)
	assert.Contains(t, ai.RequestBody(model.requests()[0]), "newer", "without an id the request is built anew")
}

func TestStartAI_PreviewExpires(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	unknown := diagnose(aiRef)
	unknown.PreviewID = "gone"
	assertExpired(t, f, unknown)

	old := previewAs(t, f, diagnose(aiRef))
	f.core.aiMu.Lock()
	f.core.aiPreviews[old.PreviewID].at = time.Now().Add(-aiPreviewTTL - time.Second)
	f.core.aiMu.Unlock()
	assertExpired(t, f, old)

	first := previewAs(t, f, diagnose(aiRef))
	for range maxAIPreviews {
		previewAs(t, f, diagnose(aiRef))
	}
	assertExpired(t, f, first)
	assert.Len(t, f.core.aiPreviews, maxAIPreviews)
	assert.Empty(t, model.requests())
}

// blockGet holds the next reads of the ConfigMap until release is called.
func blockGet(f *fixture) (entered <-chan struct{}, release func()) {
	in, out := make(chan struct{}, 8), make(chan struct{})
	f.clusters["dev"].dyn.PrependReactor("get", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		in <- struct{}{}
		<-out
		return false, nil, nil
	})
	return in, sync.OnceFunc(func() { close(out) })
}

// startBlocked starts req while its evidence cannot be read.
func startBlocked(t *testing.T, f *fixture, req AIRequest) (id string, release func()) {
	t.Helper()
	entered, release := blockGet(f)
	t.Cleanup(release)
	started := make(chan string, 1)
	go func() {
		id, err := f.core.StartAI(context.Background(), req)
		assert.NoError(t, err)
		started <- id
	}()
	<-entered
	select {
	case id = <-started:
		return id, release
	case <-time.After(2 * time.Second):
		release()
		t.Fatal("StartAI did not return while gathering evidence")
		return "", release
	}
}

func waitClosed(t *testing.T, f *fixture, id string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, ok := f.events.find(func(e event.Event) bool { return e.Type == "session-closed" && e.SessionID == id })
		return ok
	}, 5*time.Second, time.Millisecond)
}

func TestStartAI_StopWhileGathering(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	f.clusters["dev"].kube.ClearActions()
	id, release := startBlocked(t, f, diagnose(aiRef))
	require.NoError(t, f.core.CloseSession(context.Background(), id))
	release()
	waitClosed(t, f, id)
	// The fake client ignores the context: only Spar can stop reading.
	for _, a := range f.clusters["dev"].kube.Actions() {
		assert.NotEqual(t, "events", a.GetResource().Resource, "read after Stop")
	}
	assert.Empty(t, model.requests())
	assert.Empty(t, f.audit.all(), "nothing was sent")
}

// blockingKeys holds Get until release is closed.
type blockingKeys struct {
	*fakeSecrets
	entered, release chan struct{}
}

func (k *blockingKeys) Get(account string) (string, error) {
	k.entered <- struct{}{}
	<-k.release
	return k.fakeSecrets.Get(account)
}

// startAtKey starts a diagnosis and holds it in the read of the API key.
func startAtKey(t *testing.T, f *fixture, request func() AIRequest) (id string, release func()) {
	t.Helper()
	keys := &blockingKeys{fakeSecrets: &fakeSecrets{values: map[string]string{}}, entered: make(chan struct{}, 1), release: make(chan struct{})}
	release = sync.OnceFunc(func() { close(keys.release) })
	t.Cleanup(release)
	f.core.aiKeys = keys.fakeSecrets
	require.NoError(t, f.core.SetAIKey(context.Background(), "p", "k", "http://localhost:1"))
	f.audit.reset()
	req := request() // with the key saved, as StartAI will find it
	f.core.aiKeys = keys
	id, err := f.core.StartAI(context.Background(), req)
	require.NoError(t, err)
	<-keys.entered
	return id, release
}

func TestStartAI_StopWhileReadingKey(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	id, release := startAtKey(t, f, func() AIRequest { return diagnose(aiRef) })
	require.NoError(t, f.core.CloseSession(context.Background(), id))
	release()
	waitClosed(t, f, id)
	assert.Empty(t, model.requests())
	assert.Empty(t, f.audit.all())
}

func TestStartAI_PolicyChangeWhileReadingKey(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	id, release := startAtKey(t, f, func() AIRequest { return diagnose(aiRef) })
	setPolicy(t, f, "dev", config.AIPolicyOff)
	release()
	waitClosed(t, f, id)
	assert.Empty(t, model.requests())
}

func TestStartAI_PolicyChangeWhileGathering(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	id, release := startBlocked(t, f, diagnose(aiRef))
	setPolicy(t, f, "dev", config.AIPolicyOff)
	release()
	waitClosed(t, f, id)
	assert.Empty(t, model.requests())
	_, ok := f.events.find(func(e event.Event) bool {
		a, is := e.AI.(AIEvent)
		return is && a.Error != nil && a.Error.Code == apierr.Forbidden
	})
	assert.True(t, ok)
}

// The policy is checked against the provider asked for, not the default.
func TestStartAI_PolicyOfRequestedProvider(t *testing.T) {
	ctx := context.Background()
	f, model := diagnoseFixture(t, true)
	s := savedAI(t, f)
	remote := s.Providers[0]
	remote.Name, remote.Local = "remote", false
	s.Providers = append(s.Providers, remote)
	s.Default = "p"
	saveAI(t, f, s)
	setPolicy(t, f, "dev", config.AIPolicyLocalOnly)

	req := diagnose(aiRef)
	req.Provider = "remote"
	_, err := f.core.StartAI(ctx, req)
	require.Error(t, err)
	assert.Equal(t, apierr.Forbidden, codeOf(t, err))
	_, err = f.core.PreviewAI(ctx, req)
	require.Error(t, err)
	assert.Empty(t, model.requests())

	s.Default = "remote"
	saveAI(t, f, s)
	req.Provider = "p"
	runAIToEnd(t, f, req)
	assert.Len(t, model.requests(), 1)
}

func TestFrontendReady_ClosesAISessions(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	model.events, model.hang = nil, true
	_, err := f.core.StartAI(context.Background(), diagnose(aiRef))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(model.requests()) == 1 }, 5*time.Second, time.Millisecond)
	require.NoError(t, f.core.FrontendReady(context.Background()))
	select {
	case <-model.cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("the provider was not cancelled by a page reload")
	}
}

func TestStartAI_SecretValuesNeverSent(t *testing.T) {
	const value = "aHVudGVyMi12ZXJ5LXNlY3JldA=="
	secret := object("v1", "Secret", "default", "creds", map[string]any{
		"data":       map[string]any{"password": value, "innocent": "cGxhaW4tdmFsdWU="},
		"stringData": map[string]any{"note": "plain-string-value"},
	})
	// An annotation no pattern would recognise: only masking the Secret does.
	secret.SetAnnotations(map[string]string{"example.com/copy": "opaque-annotation-value"})
	f := newFixture(t, secret)
	f.core.aiKeys = &fakeSecrets{values: map[string]string{}}
	model := &scriptedAI{events: textReply("ok")}
	f.core.newAI = func(config.AIProvider, string) (ai.Provider, error) { return model, nil }
	saveAI(t, f, config.AI{Providers: []config.AIProvider{{Name: "p", Kind: "openaicompat", BaseURL: "http://localhost:1/v1", Model: "m"}}})
	ref := stream.ObjectRef{Cluster: "dev", GVR: secretGVR, Namespace: "default", Name: "creds"}
	preview, err := f.core.PreviewAI(context.Background(), diagnose(ref))
	require.NoError(t, err)
	runAIToEnd(t, f, diagnose(ref))
	require.Len(t, model.requests(), 1)
	sent := preview.Body + ai.RequestBody(model.requests()[0])
	assert.Contains(t, sent, "name: creds")
	for _, v := range []string{value, "cGxhaW4tdmFsdWU=", "plain-string-value", "opaque-annotation-value"} {
		assert.NotContains(t, sent, v)
	}
}

func TestStartAI_ContentLogRedactsUserPatterns(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	s := savedAI(t, f)
	s.Redact, s.LogContent = []string{"zebra-[0-9]+"}, true
	saveAI(t, f, s)
	model.events = textReply("the reply names zebra-7")
	thread := runAIToEnd(t, f, diagnose(aiRef))[0].ThreadID
	runAIToEnd(t, f, AIRequest{Feature: "diagnose", ThreadID: thread, Text: "what is zebra-8?"})
	content, err := os.ReadFile(filepath.Join(f.dir, "ai-content.log"))
	require.NoError(t, err)
	assert.NotContains(t, string(content), "zebra-")
}

func TestStartAI_AuditWithoutUsage(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	model.events, model.hang = []ai.Event{{Kind: ai.EventText, Text: "half"}}, true
	id, err := f.core.StartAI(context.Background(), diagnose(aiRef))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(model.requests()) == 1 }, 5*time.Second, time.Millisecond)
	require.NoError(t, f.core.CloseSession(context.Background(), id))
	waitClosed(t, f, id)
	require.Len(t, f.audit.all(), 1)
	e := f.audit.all()[0]
	assert.Equal(t, "cancelled", e.Result)
	assert.Equal(t, "token usage unknown", e.Detail)
	assert.Zero(t, e.InputTokens+e.OutputTokens)

	f.audit.reset()
	model.events, model.hang = []ai.Event{{Kind: ai.EventError, Err: apierr.New(apierr.Unreachable, "p: cut")}}, false
	runAIToEnd(t, f, diagnose(aiRef))
	require.Len(t, f.audit.all(), 1)
	assert.Equal(t, "error", f.audit.all()[0].Result)
	assert.Equal(t, "token usage unknown", f.audit.all()[0].Detail)
}

func TestStartAI_PreviewAfterReconnect(t *testing.T) {
	ctx := context.Background()
	f, model := diagnoseFixture(t, false)
	req := previewAs(t, f, diagnose(aiRef))
	require.NoError(t, f.core.DisconnectCluster(ctx, "dev"))
	require.NoError(t, f.core.ConnectCluster(ctx, "dev"))
	assertExpired(t, f, req)
	assert.Empty(t, model.requests())
}

func TestStartAI_PreviewOfAnotherFollowUp(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	one := runAIToEnd(t, f, diagnose(aiRef))[0].ThreadID
	two := runAIToEnd(t, f, diagnose(aiRef))[0].ThreadID
	follow := AIRequest{Feature: "diagnose", ThreadID: one, Text: "why?"}
	for name, change := range map[string]func(*AIRequest){
		"thread": func(r *AIRequest) { r.ThreadID = two },
		"text":   func(r *AIRequest) { r.Text = "something else" },
	} {
		req := previewAs(t, f, follow)
		change(&req)
		_, err := f.core.StartAI(context.Background(), req)
		require.Error(t, err, name)
		assert.Equal(t, apierr.Conflict, codeOf(t, err), name)
	}
	assert.Len(t, model.requests(), 2)
}

// Patterns added after a thread started apply to what it sends again.
func TestStartAI_FollowUpRedactsHistory(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	model.events = textReply("the reply names zebra-7")
	thread := runAIToEnd(t, f, diagnose(aiRef))[0].ThreadID
	runAIToEnd(t, f, AIRequest{Feature: "diagnose", ThreadID: thread, Text: "what is zebra-8?"})
	s := savedAI(t, f)
	s.Redact = []string{"zebra-[0-9]+", "cm1"}
	saveAI(t, f, s)
	runAIToEnd(t, f, AIRequest{Feature: "diagnose", ThreadID: thread, Text: "and now?"})
	require.Len(t, model.requests(), 3)
	sent := ai.RequestBody(model.requests()[2])
	assert.NotContains(t, sent, "zebra-")
	assert.NotContains(t, sent, "cm1")
	assert.Contains(t, sent, "</cluster-data>")
	assert.Contains(t, sent, "and now?")
}

func sessionError(t *testing.T, f *fixture, id string) *apierr.Error {
	t.Helper()
	ev, ok := f.events.find(func(e event.Event) bool {
		a, is := e.AI.(AIEvent)
		return e.SessionID == id && is && a.Error != nil
	})
	require.True(t, ok, "no error event")
	return ev.AI.(AIEvent).Error
}

// The provider is read again right before the send.
func TestStartAI_LocalTurnedOffWhileReadingKey(t *testing.T) {
	f, model := diagnoseFixture(t, true)
	setPolicy(t, f, "dev", config.AIPolicyLocalOnly)
	id, release := startAtKey(t, f, func() AIRequest { return diagnose(aiRef) })
	s := savedAI(t, f)
	s.Providers[0].Local = false
	saveAI(t, f, s)
	release()
	waitClosed(t, f, id)
	assert.Empty(t, model.requests())
	assert.Equal(t, apierr.Forbidden, sessionError(t, f, id).Code)
}

func TestStartAI_ModelChangedWhileReadingKey(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	id, release := startAtKey(t, f, func() AIRequest { return diagnose(aiRef) })
	s := savedAI(t, f)
	s.Providers[0].Model = "other"
	saveAI(t, f, s)
	release()
	waitClosed(t, f, id)
	assert.Empty(t, model.requests())
	assert.Equal(t, apierr.Conflict, sessionError(t, f, id).Code)
}

func TestStartAI_PatternAddedWhileReadingKey(t *testing.T) {
	addPattern := func(t *testing.T, f *fixture) {
		s := savedAI(t, f)
		s.Redact = []string{"cm1"}
		saveAI(t, f, s)
	}
	t.Run("built at send", func(t *testing.T) {
		f, model := diagnoseFixture(t, false)
		id, release := startAtKey(t, f, func() AIRequest { return diagnose(aiRef) })
		addPattern(t, f)
		release()
		waitClosed(t, f, id)
		require.Len(t, model.requests(), 1)
		assert.NotContains(t, ai.RequestBody(model.requests()[0]), "cm1")
	})
	t.Run("previewed", func(t *testing.T) {
		f, model := diagnoseFixture(t, false)
		id, release := startAtKey(t, f, func() AIRequest { return previewAs(t, f, diagnose(aiRef)) })
		addPattern(t, f)
		release()
		waitClosed(t, f, id)
		assert.Empty(t, model.requests(), "what was shown is no longer what would be sent")
		assert.Equal(t, apierr.Conflict, sessionError(t, f, id).Code)
	})
}

func TestStartAI_FollowUpOverBudget(t *testing.T) {
	ctx := context.Background()
	f, model := diagnoseFixture(t, false)
	model.window = 8_000
	thread := runAIToEnd(t, f, diagnose(aiRef))[0].ThreadID
	runAIToEnd(t, f, AIRequest{Feature: "diagnose", ThreadID: thread, Text: "short"})
	long := AIRequest{Feature: "diagnose", ThreadID: thread, Text: strings.Repeat("word ", 4_000)}
	for _, call := range []func() error{
		func() error { _, err := f.core.StartAI(ctx, long); return err },
		func() error { _, err := f.core.PreviewAI(ctx, long); return err },
	} {
		err := call()
		require.Error(t, err)
		assert.Equal(t, apierr.Invalid, codeOf(t, err))
		assert.Contains(t, msgOf(t, err), "context window")
	}
	assert.Len(t, model.requests(), 2)
}

// The content log uses the patterns there are when it is written.
func TestStartAI_ContentLogUsesCurrentPatterns(t *testing.T) {
	f, model := diagnoseFixture(t, false)
	s := savedAI(t, f)
	s.LogContent = true
	saveAI(t, f, s)
	s = savedAI(t, f)
	s.Redact = []string{"zebra-[0-9]+"}
	model.events = textReply("the reply names zebra-7")
	model.during = func() { saveAI(t, f, s) }
	runAIToEnd(t, f, diagnose(aiRef))
	content, err := os.ReadFile(filepath.Join(f.dir, "ai-content.log"))
	require.NoError(t, err)
	assert.Contains(t, string(content), "the reply names")
	assert.NotContains(t, string(content), "zebra-")
}

func TestPreviewAI_Cancel(t *testing.T) {
	for name, cancel := range map[string]func(*fixture) error{
		"cancel": func(f *fixture) error { return f.core.CancelAIPreview(context.Background(), "tok") },
		"reload": func(f *fixture) error { return f.core.FrontendReady(context.Background()) },
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := diagnoseFixture(t, false)
			f.clusters["dev"].kube.ClearActions()
			entered, release := blockGet(f)
			t.Cleanup(release)
			req := diagnose(aiRef)
			req.CancelToken = "tok"
			result := make(chan error, 1)
			go func() {
				_, err := f.core.PreviewAI(context.Background(), req)
				result <- err
			}()
			<-entered
			require.NoError(t, cancel(f))
			release()
			assert.Error(t, <-result)
			for _, a := range f.clusters["dev"].kube.Actions() {
				assert.NotEqual(t, "events", a.GetResource().Resource, "read after cancel")
			}
			assert.Empty(t, f.core.aiPreviews)
			assert.Empty(t, f.core.aiCancels)
		})
	}
	f, _ := diagnoseFixture(t, false)
	require.NoError(t, f.core.CancelAIPreview(context.Background(), "unknown"))
}

// The calls are asynchronous: a cancel can arrive before its preview.
func TestPreviewAI_CancelFirst(t *testing.T) {
	ctx := context.Background()
	f, _ := diagnoseFixture(t, false)
	f.clusters["dev"].kube.ClearActions()
	f.clusters["dev"].dyn.ClearActions()
	require.NoError(t, f.core.CancelAIPreview(ctx, "early"))
	req := diagnose(aiRef)
	req.CancelToken = "early"
	_, err := f.core.PreviewAI(ctx, req)
	require.Error(t, err)
	assert.Equal(t, "cancelled by user", msgOf(t, err))
	assert.Empty(t, f.clusters["dev"].dyn.Actions(), "no reads")
	for _, a := range f.clusters["dev"].kube.Actions() {
		assert.NotEqual(t, "events", a.GetResource().Resource)
	}
	assert.Empty(t, f.core.aiPreviews)
	req.CancelToken = "other"
	_, err = f.core.PreviewAI(ctx, req)
	require.NoError(t, err)
}

func TestCancelAIPreview_EarlyCancelsAreBounded(t *testing.T) {
	ctx := context.Background()
	f, _ := diagnoseFixture(t, false)
	for i := range maxAICancelled + 10 {
		require.NoError(t, f.core.CancelAIPreview(ctx, strconv.Itoa(i)))
	}
	require.NoError(t, f.core.CancelAIPreview(ctx, strings.Repeat("x", maxAITokenLen+1)))
	assert.Len(t, f.core.aiCancelled, maxAICancelled)

	req := diagnose(aiRef)
	req.CancelToken = strconv.Itoa(maxAICancelled + 9)
	f.core.aiMu.Lock()
	f.core.aiCancelled[req.CancelToken] = time.Now().Add(-aiCancelledTTL - time.Second)
	f.core.aiMu.Unlock()
	_, err := f.core.PreviewAI(ctx, req)
	require.NoError(t, err, "an old cancel is forgotten")
}
