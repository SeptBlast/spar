package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/ssestream"
	"github.com/openai/openai-go/v3/shared"
)

// openaiCompat speaks Chat Completions, which OpenAI, Ollama, vLLM and
// LiteLLM all serve.
type openaiCompat struct {
	base
	completions openai.ChatCompletionService
}

// newOpenAI builds the completions service alone: openai.NewClient would take
// keys, headers and the address from the environment.
func newOpenAI(b base) *openaiCompat {
	opts := []option.RequestOption{
		option.WithBaseURL(b.p.BaseURL),
		option.WithHTTPClient(httpClient),
		option.WithMaxRetries(0),
	}
	if b.key != "" {
		opts = append(opts, option.WithAPIKey(b.key))
	}
	return &openaiCompat{base: b, completions: openai.NewChatCompletionService(opts...)}
}

func (o *openaiCompat) params(req ChatRequest) (openai.ChatCompletionNewParams, error) {
	p := openai.ChatCompletionNewParams{
		Model:         o.p.Model,
		StreamOptions: openai.ChatCompletionStreamOptionsParam{IncludeUsage: openai.Bool(true)},
	}
	// OpenAI's newer models refuse max_tokens; other servers know only it.
	if u, err := url.Parse(o.p.BaseURL); err == nil && u.Hostname() == "api.openai.com" {
		p.MaxCompletionTokens = openai.Int(maxTokens(req))
	} else {
		p.MaxTokens = openai.Int(maxTokens(req))
	}
	if req.System != "" {
		p.Messages = append(p.Messages, openai.SystemMessage(req.System))
	}
	for _, m := range req.Messages {
		switch {
		case m.Role == RoleUser:
			p.Messages = append(p.Messages, openai.UserMessage(m.Text))
		case m.Role == RoleAssistant:
			a := openai.ChatCompletionAssistantMessageParam{}
			if m.Text != "" {
				a.Content.OfString = openai.String(m.Text)
			}
			for _, call := range m.ToolCalls {
				a.ToolCalls = append(a.ToolCalls, openai.ChatCompletionMessageToolCallUnionParam{
					OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
						ID:       call.ID,
						Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{Name: call.Name, Arguments: string(call.Args)},
					},
				})
			}
			p.Messages = append(p.Messages, openai.ChatCompletionMessageParamUnion{OfAssistant: &a})
		case m.Role == RoleTool && m.ToolResult != nil:
			content := m.ToolResult.Content
			if m.ToolResult.IsError {
				content = "error: " + content
			}
			p.Messages = append(p.Messages, openai.ToolMessage(content, m.ToolResult.CallID))
		default:
			return p, errMessage(m)
		}
	}
	for _, t := range req.Tools {
		s, err := schema(t)
		if err != nil {
			return p, err
		}
		f := shared.FunctionDefinitionParam{Name: t.Name, Parameters: s}
		if t.Description != "" {
			f.Description = openai.String(t.Description)
		}
		p.Tools = append(p.Tools, openai.ChatCompletionFunctionTool(f))
	}
	return p, nil
}

// Stream implements Provider.
func (o *openaiCompat) Stream(ctx context.Context, req ChatRequest) (<-chan Event, error) {
	params, err := o.params(req)
	if err != nil {
		return nil, err
	}
	return run(ctx, func(e emitter) { o.reply(e, params) }), nil
}

// pending is a tool call arriving in pieces.
type pending struct {
	index    int64
	id, name string
	args     strings.Builder
}

func (o *openaiCompat) reply(e emitter, params openai.ChatCompletionNewParams) {
	var refused refusal
	stream := o.completions.NewStreaming(e.ctx, params, option.WithMiddleware(refused.capture))
	defer func() { _ = stream.Close() }()
	var (
		calls    []*pending
		usage    *Usage
		finished bool
	)
	for stream.Next() {
		chunk := stream.Current()
		if u := chunk.Usage; u.PromptTokens > 0 || u.CompletionTokens > 0 {
			usage = &Usage{InputTokens: int(u.PromptTokens), OutputTokens: int(u.CompletionTokens)}
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		choice := chunk.Choices[0]
		finished = finished || choice.FinishReason != ""
		if choice.Delta.Content != "" {
			e.send(Event{Kind: EventText, Text: choice.Delta.Content})
		}
		for _, d := range choice.Delta.ToolCalls {
			var call *pending
			for _, c := range calls {
				if c.index == d.Index {
					call = c
				}
			}
			// Some servers number every call 0: a new ID is a new call.
			if call == nil || d.ID != "" && call.id != "" && d.ID != call.id {
				call = &pending{index: d.Index}
				calls = append(calls, call)
			}
			if d.ID != "" {
				call.id = d.ID
			}
			if d.Function.Name != "" {
				call.name = d.Function.Name
			}
			call.args.WriteString(d.Function.Arguments)
		}
	}
	if err := stream.Err(); err != nil || refused.status != 0 {
		var se *ssestream.StreamError
		if refused.status == 0 && errors.As(err, &se) {
			refused = streamRefusal(se.Event.Data)
		}
		o.fail(e, err, refused)
		return
	}
	if !finished {
		o.fail(e, errCut, refusal{})
		return
	}
	out := make([]ToolCall, 0, len(calls))
	for i, c := range calls {
		a, err := args([]byte(c.args.String()))
		if err != nil {
			o.fail(e, err, refusal{})
			return
		}
		if c.id == "" { // a result must name its call
			c.id = fmt.Sprintf("call_%d", i+1)
		}
		out = append(out, ToolCall{ID: c.id, Name: c.name, Args: a})
	}
	e.finish(out, usage)
}

// streamRefusal is the error a server sent inside a stream: its HTTP status is
// in status or code, else implied by type; unknown ones stay worth retrying.
func streamRefusal(data []byte) refusal {
	var v struct {
		Error struct {
			Status, Code any
			Type         string
		}
	}
	_ = json.Unmarshal(data, &v) // a string error has only a message
	r := refusal{status: http.StatusInternalServerError, message: errorMessage(data), streamed: true}
	if s, ok := streamStatus[v.Error.Type]; ok {
		r.status = s
	}
	for _, field := range []any{v.Error.Code, v.Error.Status} {
		if n, err := strconv.Atoi(fmt.Sprint(field)); err == nil && n >= 400 && n < 600 {
			r.status = n
		}
	}
	return r
}
