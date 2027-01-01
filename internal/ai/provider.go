// Package ai talks to the model providers the user configured. Nothing here
// contacts a provider unless Stream is called.
package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
)

// The provider kinds of config.AIProvider.
const (
	KindAnthropic    = "anthropic"
	KindOpenAICompat = "openaicompat"
)

// The roles of a Message.
const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

// The kinds of an Event.
const (
	EventText     = "text"
	EventToolCall = "tool-call"
	EventUsage    = "usage"
	EventDone     = "done"
	EventError    = "error"
	// EventToolResult is emitted by RunLoop, never by a provider.
	EventToolResult = "tool-result"
)

// Message is one turn of a conversation.
type Message struct {
	Role       string // user | assistant | tool
	Text       string
	ToolCalls  []ToolCall
	ToolResult *ToolResult
}

// ToolDef describes a tool to the model; Schema is the JSON Schema of its
// arguments, empty for none.
type ToolDef struct {
	Name, Description string
	Schema            json.RawMessage
}

// ToolCall is the model asking for a tool.
type ToolCall struct {
	ID, Name string
	Args     json.RawMessage
}

// ToolResult answers the ToolCall with CallID.
type ToolResult struct {
	CallID, Content string
	IsError         bool
}

// ChatRequest is one model request.
type ChatRequest struct {
	System    string
	Messages  []Message
	Tools     []ToolDef
	MaxTokens int // 0 means the default
}

// Event is one piece of a streamed reply. Err is an *apierr.Error.
type Event struct {
	Kind   string // text | tool-call | tool-result | usage | done | error
	Text   string
	Call   *ToolCall
	Result *ToolResult
	Usage  *Usage
	Err    error
}

// Usage is what the provider says a request cost.
type Usage struct{ InputTokens, OutputTokens int }

// Caps are what a provider can do.
type Caps struct {
	ToolUse       bool
	ContextWindow int
	Local         bool
}

// Provider is a configured model endpoint.
type Provider interface {
	Name() string
	// Stream sends req. The channel yields the reply and ends with a done or
	// an error event, then closes; it closes without either once ctx is done.
	Stream(ctx context.Context, req ChatRequest) (<-chan Event, error)
	Capabilities() Caps
}

const (
	anthropicURL     = "https://api.anthropic.com"
	defaultMaxTokens = 4096
	maxNameLen       = 64
	maxErrorLen      = 500
	maxErrorBody     = 16 << 10
)

// BaseURL is the address requests to p go to.
func BaseURL(p config.AIProvider) string {
	switch {
	case p.Kind != KindAnthropic:
		return p.BaseURL
	case p.BaseURL == "":
		return anthropicURL
	}
	// The SDK adds /v1 itself.
	return strings.TrimSuffix(strings.TrimSuffix(p.BaseURL, "/"), "/v1")
}

// Loopback reports whether rawURL points at this machine.
func Loopback(rawURL string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && slices.Contains([]string{"127.0.0.1", "localhost", "::1"}, u.Hostname())
}

// Validate refuses a provider Spar will not use. It contacts nothing.
func Validate(p config.AIProvider) error {
	invalid := func(format string, args ...any) error { return apierr.New(apierr.Invalid, format, args...) }
	switch {
	case strings.TrimSpace(p.Name) != p.Name || p.Name == "" || len(p.Name) > maxNameLen || strings.ContainsFunc(p.Name, unicode.IsControl):
		return invalid("a provider needs a name of at most %d characters on one line", maxNameLen)
	case p.Kind != KindAnthropic && p.Kind != KindOpenAICompat:
		return invalid("the provider kind must be anthropic or openaicompat")
	case strings.TrimSpace(p.Model) == "":
		return invalid("a model name is required")
	case p.ContextWindow < 0:
		return invalid("the context window must not be negative")
	}
	for _, price := range []float64{p.PriceInPerMTok, p.PriceOutPerMTok} {
		if math.IsNaN(price) || price < 0 || price > config.MaxPrice {
			return invalid("a token price must be between 0 and %d", int(config.MaxPrice))
		}
	}
	return validURL(BaseURL(p))
}

// validURL allows https, and http only to this machine, as for metrics URLs
// (ADR 0010). Its messages never quote the URL, which may hold a credential.
func validURL(raw string) error {
	u, err := url.Parse(raw)
	switch {
	// A Unicode host can pass for another in the confirmation dialog.
	case err != nil || u.Hostname() == "" || u.Opaque != "" || strings.ContainsFunc(u.Host, func(r rune) bool { return r <= ' ' || r > '~' }):
		return apierr.New(apierr.Invalid, "the provider needs a URL")
	case u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return apierr.New(apierr.Invalid, "the provider URL must not have a user, query or fragment")
	case u.Scheme == "https" || u.Scheme == "http" && Loopback(raw):
		return nil
	}
	return apierr.New(apierr.Invalid, "the provider URL must use https; http is allowed only for localhost")
}

// New returns the provider p with its API key, "" for none.
func New(p config.AIProvider, key string) (Provider, error) {
	if err := Validate(p); err != nil {
		return nil, err
	}
	b := base{p: p, key: key}
	if p.Kind == KindAnthropic {
		return newAnthropic(b), nil
	}
	return newOpenAI(b), nil
}

// httpClient follows no redirect: one would carry the key and the request to
// an address the user did not configure.
var httpClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// base is what the two providers share.
type base struct {
	p   config.AIProvider
	key string
}

func (b base) Name() string { return b.p.Name }

func (b base) Capabilities() Caps {
	window := b.p.ContextWindow
	switch {
	case window > 0:
	case b.p.Kind == KindAnthropic:
		window = 200_000
	case b.p.Local:
		// What a local server gives a model unless told otherwise is small.
		window = 8_192
	default:
		window = 128_000
	}
	return Caps{ToolUse: b.p.ToolUse, ContextWindow: window, Local: b.p.Local}
}

// emitter sends events until ctx is done.
type emitter struct {
	ctx context.Context
	ch  chan Event
}

func (e emitter) send(ev Event) {
	select {
	case e.ch <- ev:
	case <-e.ctx.Done():
	}
}

// run streams a reply in the background.
func run(ctx context.Context, reply func(emitter)) <-chan Event {
	e := emitter{ctx: ctx, ch: make(chan Event)}
	go func() {
		defer close(e.ch)
		reply(e)
	}()
	return e.ch
}

// finish ends a reply whose stream was read in full.
func (e emitter) finish(calls []ToolCall, usage *Usage) {
	for i := range calls {
		e.send(Event{Kind: EventToolCall, Call: &calls[i]})
	}
	if usage != nil {
		e.send(Event{Kind: EventUsage, Usage: usage})
	}
	e.send(Event{Kind: EventDone})
}

// StatusError is the Err of an Event for a request the provider refused:
// Status is its HTTP status, or the one its stream error stands for, and
// Message its own words.
type StatusError struct {
	Status  int
	Message string
	err     *apierr.Error
}

func (e *StatusError) Error() string { return e.err.Error() }

// Unwrap gives the *apierr.Error.
func (e *StatusError) Unwrap() error { return e.err }

// refusal is the provider's error reply; the zero value is none.
type refusal struct {
	status  int
	message string
	// streamed errors arrive in a reply that began well.
	streamed bool
}

// capture is SDK middleware reading an HTTP error reply before the SDK does:
// it loses the status of bodies it does not expect.
func (r *refusal) capture(req *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	res, err := next(req)
	if err != nil || res.StatusCode < http.StatusMultipleChoices {
		return res, err
	}
	body, _ := io.ReadAll(io.LimitReader(res.Body, maxErrorBody)) // what was read is enough
	_ = res.Body.Close()
	r.status, r.message = res.StatusCode, errorMessage(body)
	res.Body = io.NopCloser(strings.NewReader("{}"))
	return res, nil
}

// streamStatus are the HTTP statuses the error types inside a stream stand
// for, at Claude and OpenAI.
var streamStatus = map[string]int{
	"invalid_request_error": http.StatusBadRequest,
	"authentication_error":  http.StatusUnauthorized,
	"billing_error":         http.StatusPaymentRequired,
	"permission_error":      http.StatusForbidden,
	"not_found_error":       http.StatusNotFound,
	"request_too_large":     http.StatusRequestEntityTooLarge,
	"rate_limit_error":      http.StatusTooManyRequests,
}

// errorMessage finds the provider's message in an error body: error.message, a
// string error, message or detail, or the items of a detail list. Nothing else
// of a JSON body is quoted: it may echo the request.
func errorMessage(body []byte) string {
	var v struct{ Error, Message, Detail any }
	if err := json.Unmarshal(body, &v); err != nil {
		text := strings.TrimSpace(string(body))
		// A proxy's error page, or JSON too long to have been read in full.
		if text == "" || strings.ContainsRune("<{[", rune(text[0])) {
			return ""
		}
		return text
	}
	if o, ok := v.Error.(map[string]any); ok {
		if m, ok := o["message"].(string); ok && m != "" {
			return m
		}
	}
	for _, f := range []any{v.Error, v.Message, v.Detail} {
		if s, ok := f.(string); ok && s != "" {
			return s
		}
	}
	items, ok := v.Detail.([]any)
	if !ok {
		items = []any{v.Detail}
	}
	var out []string
	for _, item := range items {
		if m := detailMessage(item); m != "" {
			out = append(out, m)
		}
	}
	return strings.Join(out, "; ")
}

// detailMessage is one FastAPI detail item as "loc: msg"; its input is the
// request and is left out.
func detailMessage(item any) string {
	o, ok := item.(map[string]any)
	if !ok {
		return ""
	}
	msg, _ := o["msg"].(string)
	loc, ok := o["loc"].([]any)
	if msg == "" || !ok {
		return msg
	}
	path := make([]string, len(loc))
	for i, part := range loc {
		path[i] = fmt.Sprint(part)
	}
	return strings.Join(path, ".") + ": " + msg
}

// fail ends a reply with r, or with err when the provider refused nothing, as
// an *apierr.Error without the key.
func (b base) fail(e emitter, err error, r refusal) {
	if e.ctx.Err() != nil {
		return
	}
	code := apierr.Unreachable
	switch s := r.status; {
	case s == http.StatusUnauthorized || s == http.StatusForbidden:
		code = apierr.Forbidden
	case s >= 400 && s < 500 && s != http.StatusTooManyRequests && s != http.StatusRequestTimeout:
		code = apierr.Invalid
	}
	redact := func(s string) string {
		if b.key == "" {
			return s
		}
		return strings.ReplaceAll(s, b.key, "[REDACTED]")
	}
	r.message = redact(r.message)
	var msg string
	switch {
	case r.status == 0:
		msg = redact(err.Error())
	case r.streamed:
		msg = r.message
	default:
		msg = fmt.Sprintf("%d %s", r.status, http.StatusText(r.status))
		if r.message != "" {
			msg += ": " + r.message
		}
	}
	if len(msg) > maxErrorLen {
		msg = strings.ToValidUTF8(msg[:maxErrorLen], "") + "..."
	}
	var out error = apierr.New(code, "%s: %s", b.p.Name, msg)
	if r.status != 0 {
		out = &StatusError{Status: r.status, Message: r.message, err: apierr.As(out)}
	}
	e.send(Event{Kind: EventError, Err: out})
}

var errCut = errors.New("the reply stopped before it was complete")

// args is a tool call's arguments, {} when it has none.
func args(raw []byte) (json.RawMessage, error) {
	if len(raw) == 0 {
		return json.RawMessage(`{}`), nil
	}
	if !json.Valid(raw) {
		return nil, errCut
	}
	return raw, nil
}

// schema is a tool's argument schema, one without arguments when it has none.
func schema(t ToolDef) (map[string]any, error) {
	if len(t.Schema) == 0 {
		return map[string]any{"type": "object", "properties": map[string]any{}}, nil
	}
	var out map[string]any
	// null unmarshals without an error, and leaves out nil.
	if err := json.Unmarshal(t.Schema, &out); err != nil || out == nil {
		return nil, apierr.New(apierr.Invalid, "the schema of tool %q is not a JSON object", t.Name)
	}
	return out, nil
}

func maxTokens(req ChatRequest) int64 {
	if req.MaxTokens > 0 {
		return int64(req.MaxTokens)
	}
	return defaultMaxTokens
}

func errMessage(m Message) error {
	return apierr.New(apierr.Invalid, "a %q message cannot be sent", m.Role)
}
