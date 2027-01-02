package core

import (
	"context"
	"crypto/rand"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/SeptBlast/spar/internal/ai"
	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

const (
	aiSession       = "ai"
	featureDiagnose = "diagnose"

	// maxContextWindow and contextShare give the context budget of a request;
	// the rest of the window is for the reply.
	maxContextWindow = 200_000
	contextShare     = 0.5
	maxAIReplyBytes  = 1 << 20
	// maxAIThreads and maxThreadMessages bound what is held in memory.
	maxAIThreads      = 50
	maxThreadMessages = 12
	// Previews not sent yet are few and short-lived.
	maxAIPreviews = 16
	aiPreviewTTL  = 10 * time.Minute
	// aiGatherTimeout bounds reading the evidence of a request.
	aiGatherTimeout = 30 * time.Second
	// aiLogTimeout bounds one log read: the API server takes about as long as
	// aiGatherTimeout to give up on an unreachable kubelet.
	aiLogTimeout  = 8 * time.Second
	maxAITokenLen = 128
	// Cancels that came before their preview are remembered, this many and
	// this long.
	maxAICancelled = 64
	aiCancelledTTL = time.Minute

	aiContentLog = "ai-content.log"
)

// The kinds of an AIEvent.
const (
	aiText   = "text"
	aiUsage  = "usage"
	aiAnswer = "answer"
	aiError  = "error"
)

// AIRequest asks a model about an object, or continues a thread.
type AIRequest struct {
	Feature  string            `json:"feature"`            // diagnose | explain | ask
	Provider string            `json:"provider,omitempty"` // "" = default
	Object   *stream.ObjectRef `json:"object,omitempty"`
	Clusters []string          `json:"clusters,omitempty"` // ask
	Text     string            `json:"text,omitempty"`     // ask / explain
	ThreadID string            `json:"threadId,omitempty"` // continue a thread
	// PreviewID sends exactly what PreviewAI returned under this id.
	PreviewID string `json:"previewId,omitempty"`
	// CancelToken names a PreviewAI call for CancelAIPreview.
	CancelToken string `json:"cancelToken,omitempty"`
}

// AIPreview is what StartAI would send, and where.
type AIPreview struct {
	Provider string `json:"provider"`
	Local    bool   `json:"local"`
	Body     string `json:"body"` // the exact redacted request
	Tokens   int    `json:"tokens"`
	// PreviewID makes StartAI send this body; it works once.
	PreviewID string `json:"previewId"`
}

// AIEvent is the ai field of a session-data event of an AI session. The first
// one is an empty text with the ThreadID.
type AIEvent struct {
	Kind         string        `json:"kind"` // text | tool-call | tool-result | usage | answer | error
	ThreadID     string        `json:"threadId,omitempty"`
	Text         string        `json:"text,omitempty"` // of an answer: the reply without its JSON block
	InputTokens  int           `json:"inputTokens,omitempty"`
	OutputTokens int           `json:"outputTokens,omitempty"`
	Answer       *AIAnswer     `json:"answer,omitempty"`
	Tool         *AITool       `json:"tool,omitempty"`
	Error        *apierr.Error `json:"error,omitempty"`
}

// AIAnswer is a structured diagnosis.
type AIAnswer struct {
	LikelyCause string       `json:"likelyCause"`
	Evidence    []AIEvidence `json:"evidence"`
	NextSteps   []string     `json:"nextSteps"`
	Patch       string       `json:"patch,omitempty"`
	// PatchApplies says that Patch is one object, the thread's, with nothing
	// removed from it by redaction: only such a patch is offered to Apply.
	PatchApplies bool `json:"patchApplies,omitempty"`
	// PatchBlocked says why a Patch cannot be applied, when there is more to
	// say than that it is not this object.
	PatchBlocked string `json:"patchBlocked,omitempty"`
	// ResourceVersion is the object's when the model's evidence was read: an
	// Apply of Patch is made against it.
	ResourceVersion string `json:"resourceVersion,omitempty"`
}

// AIEvidence is one finding. Ref is set when Object names a type the cluster
// serves.
type AIEvidence struct {
	Text   string            `json:"text"`
	Object string            `json:"object"`
	Ref    *stream.ObjectRef `json:"ref,omitempty"`
}

type aiThread struct {
	feature string
	// scope and used are the clusters of an Ask thread: those it may read and
	// those it holds data of.
	scope, used []string
	object      stream.ObjectRef
	provider    string
	system      string
	messages    []ai.Message
	// live and whole are as in aiPrepared.
	live   *unstructured.Unstructured
	whole  bool
	hidden bool
}

// aiPrepared is a checked request and what it was made for.
type aiPrepared struct {
	// req is empty until built: gathering the evidence of an object is slow.
	feature     string
	scope, used []string // of ask
	// listed are the clusters of an ask that its system prompt names.
	listed   []string
	req      ai.ChatRequest
	built    bool
	ref      stream.ObjectRef
	conn     *cluster.Conn
	provider config.AIProvider
	patterns []string
	redact   []*regexp.Regexp // patterns, compiled
	threadID string
	text     string
	// previewed requests are sent as shown, or not at all.
	previewed bool
	// live is the object as the evidence was read, which a fix is made
	// against; whole says that the model was shown all of it.
	live  *unstructured.Unstructured
	whole bool
	// hidden says that values of live were removed or changed in what the
	// model was shown.
	hidden bool
	at     time.Time // when it was previewed
}

// same reports whether q asks what p was previewed for, and of the same
// endpoint, model and redaction.
func (p *aiPrepared) same(q *aiPrepared) bool {
	return p.ref == q.ref && p.conn == q.conn && p.provider == q.provider && p.threadID == q.threadID &&
		p.text == q.text && slices.Equal(p.patterns, q.patterns) &&
		p.feature == q.feature && slices.Equal(p.scope, q.scope)
}

var errPreviewExpired = apierr.New(apierr.Conflict, "The preview expired: review it again")

// aiAllowed applies the AI policy of a cluster to a provider.
func (c *Core) aiAllowed(clusterID string, p config.AIProvider) error {
	switch c.tags(clusterID).EffectiveAIPolicy() {
	case config.AIPolicyAny:
		return nil
	case config.AIPolicyLocalOnly:
		if p.Local {
			return nil
		}
		return apierr.New(apierr.Forbidden, "This cluster allows only local AI providers, and %q is not marked Local", p.Name)
	}
	return apierr.New(apierr.Forbidden, "AI is off for this cluster")
}

// planAI checks req and the AI policy against the provider it names. It
// reads no evidence and contacts nothing.
func (c *Core) planAI(ctx context.Context, req AIRequest) (*aiPrepared, error) {
	if req.Feature == featureAsk {
		return c.planAsk(req)
	}
	if req.Feature != featureDiagnose && req.Feature != featureExplain {
		return nil, apierr.New(apierr.Invalid, "the AI feature %q is not supported", req.Feature)
	}
	var thread *aiThread
	if req.ThreadID != "" {
		c.aiMu.Lock()
		thread = c.aiThreads[req.ThreadID]
		c.aiMu.Unlock()
		if thread == nil || (thread.feature != featureDiagnose && thread.feature != featureExplain) {
			return nil, apierr.New(apierr.NotFound, "this AI thread is gone; start again")
		}
		if req.Feature != thread.feature {
			return nil, apierr.New(apierr.Invalid, "the AI thread is of another feature")
		}
		if req.Object != nil && *req.Object != thread.object {
			return nil, apierr.New(apierr.Invalid, "the AI thread is about another object")
		}
		req.Object = &thread.object
		if req.Provider == "" {
			req.Provider = thread.provider
		}
	}
	if req.Object == nil {
		return nil, apierr.New(apierr.Invalid, "an object is required")
	}
	ref := *req.Object
	if err := validRef(ref); err != nil {
		return nil, err
	}
	p, err := c.aiConfig(req.Provider)
	if err != nil {
		return nil, err
	}
	if err := c.aiAllowed(ref.Cluster, p); err != nil {
		return nil, err
	}
	conn, err := c.conn(ctx, ref.Cluster)
	if err != nil {
		return nil, err
	}
	out := &aiPrepared{feature: req.Feature, ref: ref, conn: conn, provider: p, patterns: c.clusters.Config().AI.Redact, threadID: req.ThreadID, text: req.Text}
	if req.Feature == featureExplain && thread == nil {
		if _, err := fieldPath(req.Text); err != nil {
			return nil, err
		}
	}
	if out.redact, err = compileRedaction(out.patterns); err != nil {
		return nil, err
	}
	if thread != nil && req.Text != "" {
		if len(thread.messages) >= maxThreadMessages {
			return nil, apierr.New(apierr.Invalid, "this AI thread is full; start a new one")
		}
		// What the user typed is sent as typed.
		// The history is redacted again: patterns may have been added since.
		out.live, out.whole, out.hidden = thread.live, thread.whole, thread.hidden
		history := slices.Clone(thread.messages)
		for i := range history {
			text := ai.Redact(history[i].Text, out.redact)
			out.hidden = out.hidden || history[i].Role == ai.RoleUser && text != history[i].Text
			history[i].Text = text
		}
		out.req = ai.ChatRequest{System: thread.system, Messages: append(history, ai.Message{Role: ai.RoleUser, Text: req.Text})}
		out.built = true
		provider, err := c.newAI(p, "") // only for its capabilities
		if err != nil {
			return nil, err
		}
		if ai.EstimateTokens(ai.RequestBody(out.req)) > inputBudget(provider) {
			return nil, apierr.New(apierr.Invalid, "This follow-up and the thread so far do not fit the model's context window; diagnose again to start a new thread")
		}
	}
	return out, nil
}

// inputBudget is the tokens a request to provider may have; the rest of the
// context window is for the reply (ADR 0011).
func inputBudget(provider ai.Provider) int {
	return int(float64(min(provider.Capabilities().ContextWindow, maxContextWindow)) * contextShare)
}

func compileRedaction(patterns []string) ([]*regexp.Regexp, error) {
	var out []*regexp.Regexp
	for i, pattern := range patterns {
		re, err := ai.CompilePattern(pattern)
		// Sending without a pattern the user asked for would leak what it hides.
		if err != nil {
			return nil, apierr.New(apierr.Invalid, "redaction pattern %d is not usable; fix it in Settings", i+1)
		}
		out = append(out, re)
	}
	return out, nil
}

// recheckAI reads the provider and the redaction patterns again right before
// p is sent, since gathering and the Keychain can take long, and applies the
// policy to what they are now.
func (c *Core) recheckAI(p *aiPrepared) error {
	now, err := c.aiConfig(p.provider.Name)
	if err != nil {
		return err
	}
	if err := c.aiAllowed(p.ref.Cluster, now); err != nil {
		return err
	}
	patterns := c.clusters.Config().AI.Redact
	changed := !slices.Equal(patterns, p.patterns)
	switch {
	case p.previewed && (changed || now != p.provider):
		return errPreviewExpired
	case !sameAIModel(now, p.provider):
		return apierr.New(apierr.Conflict, "The AI provider changed: try again")
	case changed:
		redact, err := compileRedaction(patterns)
		if err != nil {
			return err
		}
		messages := slices.Clone(p.req.Messages)
		cluster := messages
		// What the user typed is sent as typed.
		if p.threadID != "" && p.text != "" {
			cluster = messages[:len(messages)-1]
		}
		for i := range cluster {
			text := ai.Redact(cluster[i].Text, redact)
			p.hidden = p.hidden || cluster[i].Role == ai.RoleUser && text != cluster[i].Text
			cluster[i].Text = text
		}
		p.req.Messages, p.patterns, p.redact = messages, patterns, redact
	}
	p.provider = now
	return nil
}

// buildAI gathers the evidence about p's object and fits it to the provider.
func (c *Core) buildAI(ctx context.Context, p *aiPrepared) (err error) {
	if p.built {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, c.aiGatherTimeout)
	defer cancel()
	defer func() {
		if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) && apierr.As(err).Code != apierr.AuthExpired {
			err = apierr.New(apierr.Unavailable, "Reading the evidence took too long; the cluster may be slow or a node unreachable")
		}
	}()
	provider, err := c.newAI(p.provider, "") // only for its capabilities
	if err != nil {
		return err
	}
	if p.feature == featureExplain {
		return c.buildExplain(ctx, p, provider)
	}
	ev, kind, done, err := c.aiEvidence(ctx, p.conn, p.ref)
	defer func() { _ = done() }() // returned below once the logs are read
	if err != nil {
		return err
	}
	name := p.ref.Name
	if p.ref.Namespace != "" {
		name = p.ref.Namespace + "/" + name
	}
	target := ai.Redact(kind+" "+name, p.redact)
	budget := inputBudget(provider) - ai.EstimateTokens(ai.RequestBody(ai.DiagnoseRequest(target, nil)))
	blocks, err := ai.BuildContext(ctx, ev, budget, p.redact)
	// A rejected credential met while reading a log comes first: it also
	// ends the session.
	if ferr := done(); ferr != nil {
		return ferr
	}
	if err != nil {
		return apierr.As(err)
	}
	p.req, p.built = ai.DiagnoseRequest(target, blocks), true
	p.live = ev.Spec
	if i := slices.IndexFunc(blocks, func(b ai.Block) bool { return strings.HasPrefix(b.Source, "spec ") }); i >= 0 {
		p.whole, p.hidden = !blocks[i].Truncated, blocks[i].Hidden
	}
	return nil
}

// PreviewAI builds what StartAI would send for req and sends nothing.
func (c *Core) PreviewAI(ctx context.Context, req AIRequest) (AIPreview, error) {
	ctx, done, err := c.cancellablePreview(ctx, req.CancelToken)
	if err != nil {
		return AIPreview{}, err
	}
	defer done()
	p, err := c.planAI(ctx, req)
	if err == nil {
		err = c.buildAI(ctx, p)
	}
	if err == nil {
		err = ctx.Err() // cancelled: keep nothing
	}
	if err != nil {
		return AIPreview{}, wrap(err)
	}
	body := ai.RequestBody(p.req)
	return AIPreview{
		Provider: p.provider.Name, Local: p.provider.Local, Body: body, Tokens: ai.EstimateTokens(body),
		PreviewID: c.keepPreview(p),
	}, nil
}

// cancellablePreview is ctx, cancelled by CancelAIPreview(token) and by a
// reload of the page; done forgets the token. "" cannot be cancelled by name.
func (c *Core) cancellablePreview(ctx context.Context, token string) (context.Context, func(), error) {
	if token == "" {
		return ctx, func() {}, nil
	}
	if len(token) > maxAITokenLen {
		return nil, nil, apierr.New(apierr.Invalid, "the cancel token is too long")
	}
	ctx, cancel := context.WithCancel(ctx)
	c.aiMu.Lock()
	defer c.aiMu.Unlock()
	at, early := c.aiCancelled[token]
	delete(c.aiCancelled, token)
	if early && time.Since(at) <= aiCancelledTTL {
		cancel()
		return nil, nil, apierr.New(apierr.Forbidden, cancelledMessage)
	}
	if _, busy := c.aiCancels[token]; busy {
		cancel()
		return nil, nil, apierr.New(apierr.Conflict, "the cancel token is already in use")
	}
	c.aiCancels[token] = cancel
	return ctx, func() {
		cancel()
		c.aiMu.Lock()
		delete(c.aiCancels, token)
		c.aiMu.Unlock()
	}, nil
}

// CancelAIPreview stops a running PreviewAI and its reads, or the one that
// has yet to register the token: the two calls are not ordered. An unknown or
// finished token is not an error.
func (c *Core) CancelAIPreview(_ context.Context, token string) error {
	c.aiMu.Lock()
	defer c.aiMu.Unlock()
	if cancel := c.aiCancels[token]; cancel != nil {
		cancel()
		return nil
	}
	if token == "" || len(token) > maxAITokenLen {
		return nil
	}
	oldest := ""
	for k, at := range c.aiCancelled {
		switch {
		case time.Since(at) > aiCancelledTTL:
			delete(c.aiCancelled, k)
		case oldest == "" || at.Before(c.aiCancelled[oldest]):
			oldest = k
		}
	}
	if len(c.aiCancelled) >= maxAICancelled {
		delete(c.aiCancelled, oldest)
	}
	c.aiCancelled[token] = time.Now()
	return nil
}

func (c *Core) stopAIPreviews() {
	c.aiMu.Lock()
	defer c.aiMu.Unlock()
	for _, cancel := range c.aiCancels {
		cancel()
	}
}

// keepPreview holds p until StartAI takes it, dropping the expired ones and,
// when full, the oldest.
func (c *Core) keepPreview(p *aiPrepared) string {
	id := rand.Text()
	c.aiMu.Lock()
	defer c.aiMu.Unlock()
	p.at = time.Now()
	oldest := ""
	for k, v := range c.aiPreviews {
		switch {
		case time.Since(v.at) > aiPreviewTTL:
			delete(c.aiPreviews, k)
		case oldest == "" || v.at.Before(c.aiPreviews[oldest].at):
			oldest = k
		}
	}
	if len(c.aiPreviews) >= maxAIPreviews {
		delete(c.aiPreviews, oldest)
	}
	c.aiPreviews[id] = p
	return id
}

// takePreview removes and returns the preview id, nil when there is none.
func (c *Core) takePreview(id string) *aiPrepared {
	c.aiMu.Lock()
	defer c.aiMu.Unlock()
	p := c.aiPreviews[id]
	delete(c.aiPreviews, id)
	if p == nil || time.Since(p.at) > aiPreviewTTL {
		return nil
	}
	return p
}

// StartAI sends req to the provider in a session: with a PreviewID exactly
// what was previewed, else what it builds in the session. The reply arrives as
// session-data events, and stopping the session before the request is sent
// sends nothing. It is a read, allowed on read-only clusters, and every model
// request is audited.
func (c *Core) StartAI(ctx context.Context, req AIRequest) (string, error) {
	page := c.pageGen()
	var shown *aiPrepared
	if req.PreviewID != "" {
		if shown = c.takePreview(req.PreviewID); shown == nil {
			return "", errPreviewExpired
		}
	}
	p, err := c.planAI(ctx, req)
	if err != nil {
		return "", wrap(err)
	}
	if shown != nil {
		if !shown.same(p) {
			return "", errPreviewExpired
		}
		p = shown
		p.previewed = true
	}
	id, err := c.startSession(page, p.ref.Cluster, aiSession, func(sctx context.Context, s *ops.Session) error {
		return c.runAI(sctx, s.ID, p)
	})
	if err != nil {
		return "", wrap(err)
	}
	if p.conn == nil {
		return id, nil // a question is not one cluster's: its tools check theirs
	}
	return c.keepSession(id, p.ref.Cluster, p.conn)
}

func (c *Core) runAI(ctx context.Context, sessionID string, p *aiPrepared) error {
	emit := func(e AIEvent) { c.emit(event.Event{Type: "session-data", SessionID: sessionID, AI: e}) }
	threadID := p.threadID
	if threadID == "" {
		threadID = sessionID
	}
	emit(AIEvent{Kind: aiText, ThreadID: threadID})
	// A UI that did not ask for it must not take a stopped reply for complete.
	stopped := func() error {
		emit(AIEvent{Kind: aiError, Error: apierr.New(apierr.Unreachable, "the request was stopped")})
		return ctx.Err()
	}
	fail := func(err error) error {
		// A rejected credential ends the cluster's sessions, this one too.
		if ae := apierr.As(err); ctx.Err() == nil || ae.Code == apierr.AuthExpired {
			emit(AIEvent{Kind: aiError, Error: ae})
			return nil
		}
		return stopped()
	}
	if err := c.buildAI(ctx, p); err != nil {
		return fail(err)
	}
	key, err := c.aiKey(p.provider)
	if err != nil {
		return fail(err)
	}
	provider, err := c.newAI(p.provider, key)
	if err != nil {
		return fail(err)
	}
	if p.feature == featureAsk {
		// The loop checks the policy and audits before and after each request.
		err := c.runAsk(ctx, threadID, p, provider, emit)
		switch {
		case ctx.Err() != nil:
			return stopped()
		case err != nil:
			return fail(err)
		}
		return nil
	}
	// Last, after the Keychain, which can wait for the user: the settings or
	// the policy may have changed, or the session been stopped.
	if err := c.recheckAI(p); err != nil {
		return fail(err)
	}
	if ctx.Err() != nil {
		return stopped()
	}
	reply, usage, err := askModel(ctx, provider, p.req, emit)
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	c.auditAI(p, usage, reply, err)
	switch {
	case ctx.Err() != nil:
		return stopped()
	case err != nil:
		return fail(err)
	}
	c.keepThread(threadID, p, reply)
	if p.feature != featureDiagnose {
		return nil // only a diagnosis has an answer card and a fix
	}
	if answer, text, ok := ai.ParseAnswer(reply); ok {
		emit(AIEvent{Kind: aiAnswer, Text: text, Answer: c.aiAnswerOf(ctx, p, answer)})
	}
	return nil
}

// askModel streams one model request and returns the whole reply.
func askModel(ctx context.Context, provider ai.Provider, req ai.ChatRequest, emit func(AIEvent)) (string, ai.Usage, error) {
	var usage ai.Usage
	// Ends the provider's stream when this returns early.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	events, err := provider.Stream(ctx, req)
	if err != nil {
		return "", usage, err
	}
	var reply strings.Builder
	for ev := range events {
		switch ev.Kind {
		case ai.EventText:
			if reply.Len()+len(ev.Text) > maxAIReplyBytes {
				return reply.String(), usage, apierr.New(apierr.Invalid, "the reply is too long")
			}
			reply.WriteString(ev.Text)
			emit(AIEvent{Kind: aiText, Text: ev.Text})
		case ai.EventUsage:
			if ev.Usage != nil {
				usage = *ev.Usage
				emit(AIEvent{Kind: aiUsage, InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens})
			}
		case ai.EventError:
			return reply.String(), usage, ev.Err
		case ai.EventDone:
			return reply.String(), usage, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return reply.String(), usage, err
	}
	return reply.String(), usage, apierr.New(apierr.Unreachable, "%s: the reply stopped before it was complete", provider.Name())
}

func (c *Core) keepThread(id string, p *aiPrepared, reply string) {
	c.aiMu.Lock()
	defer c.aiMu.Unlock()
	if _, ok := c.aiThreads[id]; !ok {
		c.aiThreadIDs = append(c.aiThreadIDs, id)
		if len(c.aiThreadIDs) > maxAIThreads {
			delete(c.aiThreads, c.aiThreadIDs[0])
			c.aiThreadIDs = c.aiThreadIDs[1:]
		}
	}
	c.aiThreads[id] = &aiThread{
		feature: p.feature, scope: p.scope, used: p.used,
		object: p.ref, live: p.live, whole: p.whole, hidden: p.hidden, provider: p.provider.Name, system: p.req.System,
		messages: append(slices.Clip(p.req.Messages), ai.Message{Role: ai.RoleAssistant, Text: reply}),
	}
}

// aiAnswerOf links the findings of a to the objects of p's cluster, and
// offers its patch to Apply when it can be.
func (c *Core) aiAnswerOf(ctx context.Context, p *aiPrepared, a ai.Answer) *AIAnswer {
	ref := p.ref
	out := &AIAnswer{LikelyCause: a.LikelyCause, Evidence: []AIEvidence{}, NextSteps: nonNil(a.NextSteps), Patch: a.Patch}
	types, err := c.typesFor(ctx, ref.Cluster)
	if err != nil {
		types = &typeSet{} // no links, no Apply
	}
	if p.hidden && a.Patch != "" {
		out.PatchBlocked = "Spar hid values in this object, so it can't apply a full replacement safely"
	} else if fixed, ok := fixPatch(types, p, a.Patch); ok {
		out.Patch, out.PatchApplies, out.ResourceVersion = fixed, true, p.live.GetResourceVersion()
	}
	for _, f := range a.Evidence {
		e := AIEvidence{Text: f.Text, Object: strings.TrimSpace(f.Kind + " " + f.Name)}
		if rt, ok := typeOfKind(types, f.APIVersion, f.Kind); ok && f.Name != "" {
			target := stream.ObjectRef{Cluster: ref.Cluster, GVR: rt.GVR, Name: f.Name}
			if rt.Namespaced {
				if target.Namespace = f.Namespace; target.Namespace == "" {
					target.Namespace = ref.Namespace
				}
			}
			if validRef(target) == nil && (!rt.Namespaced || target.Namespace != "") {
				e.Ref = &target
			}
		}
		out.Evidence = append(out.Evidence, e)
	}
	return out
}

// auditAI records one model request, and its content when the user asked.
// Providers report usage at the end: a request cut short has unknown usage,
// recorded as zero and said so.
func (c *Core) auditAI(p *aiPrepared, usage ai.Usage, reply string, err error) {
	e := auditEntry("ai", p.ref)
	e.Provider, e.Model, e.Feature = p.provider.Name, p.provider.Model, p.feature
	e.InputTokens, e.OutputTokens = usage.InputTokens, usage.OutputTokens
	if errors.Is(err, context.Canceled) {
		e.Result = "cancelled"
	}
	if err != nil && usage == (ai.Usage{}) {
		e.Detail = "token usage unknown"
	}
	c.recordEntry(e, err)
	if !c.clusters.Config().AI.LogContent {
		return
	}
	if werr := c.logAIContent(p, ai.RequestBody(p.req), reply); werr != nil {
		c.recordEntry(audit.Entry{Cluster: p.ref.Cluster, Verb: "ai-content-log"}, werr)
	}
}

// aiContent is one line of the content log.
type aiContent struct {
	TS       time.Time        `json:"ts"`
	Provider string           `json:"provider"`
	Model    string           `json:"model"`
	Object   stream.ObjectRef `json:"object"`
	Request  string           `json:"request"`
	Reply    string           `json:"reply"`
}

// logAIContent appends to the content log, which is 0600 and rotates like the
// audit log. Both texts are redacted with the patterns there are now: the
// user's words and the model's were not redacted at all.
func (c *Core) logAIContent(p *aiPrepared, request, reply string) error {
	redact, err := compileRedaction(c.clusters.Config().AI.Redact)
	if err != nil {
		return err // rather no entry than one with what a pattern should hide
	}
	c.aiLogMu.Lock()
	defer c.aiLogMu.Unlock()
	l, err := audit.NewFileLogger(filepath.Join(c.dir, aiContentLog))
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }() // the write's error is what matters
	return l.Append(aiContent{
		TS: time.Now().UTC(), Provider: p.provider.Name, Model: p.provider.Model, Object: p.ref,
		Request: ai.Redact(request, redact), Reply: ai.Redact(reply, redact),
	})
}

// typeOfKind finds the type of a kind; without an apiVersion the core and apps
// groups win.
func typeOfKind(ts *typeSet, apiVersion, kind string) (rt resources.ResourceType, ok bool) {
	gv, err := schema.ParseGroupVersion(apiVersion)
	if err != nil {
		return rt, false
	}
	for _, t := range ts.types {
		switch {
		case !strings.EqualFold(t.Kind, kind) || apiVersion != "" && t.GVR.Group != gv.Group:
		case t.GVR.Group == "" || t.GVR.Group == "apps":
			return t, true
		case !ok:
			rt, ok = t, true
		}
	}
	return rt, ok
}
