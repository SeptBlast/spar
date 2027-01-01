package ai

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/anthropics/anthropic-sdk-go/packages/param"
)

type claude struct {
	base
	messages anthropic.MessageService
}

// newAnthropic builds the Messages service alone: anthropic.NewClient would
// take keys, profiles and the address from the environment.
func newAnthropic(b base) *claude {
	opts := []option.RequestOption{
		option.WithBaseURL(BaseURL(b.p)),
		option.WithHTTPClient(httpClient),
		option.WithMaxRetries(0),
	}
	if b.key != "" {
		opts = append(opts, option.WithAPIKey(b.key))
	}
	return &claude{base: b, messages: anthropic.NewMessageService(opts...)}
}

func (c *claude) params(req ChatRequest) (anthropic.MessageNewParams, error) {
	p := anthropic.MessageNewParams{Model: c.p.Model, MaxTokens: maxTokens(req)}
	if req.System != "" {
		p.System = []anthropic.TextBlockParam{{Text: req.System}}
	}
	for _, m := range req.Messages {
		var blocks []anthropic.ContentBlockParamUnion
		if m.Text != "" {
			blocks = append(blocks, anthropic.NewTextBlock(m.Text))
		}
		switch {
		case m.Role == RoleUser:
			p.Messages = append(p.Messages, anthropic.NewUserMessage(blocks...))
		case m.Role == RoleAssistant:
			for _, call := range m.ToolCalls {
				blocks = append(blocks, anthropic.NewToolUseBlock(call.ID, call.Args, call.Name))
			}
			p.Messages = append(p.Messages, anthropic.NewAssistantMessage(blocks...))
		case m.Role == RoleTool && m.ToolResult != nil:
			// The API joins consecutive user turns, so one result each is fine.
			r := m.ToolResult
			p.Messages = append(p.Messages, anthropic.NewUserMessage(anthropic.NewToolResultBlock(r.CallID, r.Content, r.IsError)))
		default:
			return p, errMessage(m)
		}
	}
	tools := req.Tools
	if len(tools) == 0 && slices.ContainsFunc(req.Messages, func(m Message) bool { return len(m.ToolCalls) > 0 }) {
		// The API refuses tool blocks in a request that declares no tools: the
		// tools of Ask are declared, and none may be called.
		for _, t := range ReadOnlyTools(nil) {
			tools = append(tools, t.Def)
		}
		p.ToolChoice = anthropic.ToolChoiceUnionParam{OfNone: &anthropic.ToolChoiceNoneParam{}}
	}
	for _, t := range tools {
		s, err := schema(t)
		if err != nil {
			return p, err
		}
		tool := anthropic.ToolParam{Name: t.Name, InputSchema: param.Override[anthropic.ToolInputSchemaParam](s)}
		if t.Description != "" {
			tool.Description = anthropic.String(t.Description)
		}
		p.Tools = append(p.Tools, anthropic.ToolUnionParam{OfTool: &tool})
	}
	return p, nil
}

// Stream implements Provider.
func (c *claude) Stream(ctx context.Context, req ChatRequest) (<-chan Event, error) {
	params, err := c.params(req)
	if err != nil {
		return nil, err
	}
	return run(ctx, func(e emitter) { c.reply(e, params) }), nil
}

func (c *claude) reply(e emitter, params anthropic.MessageNewParams) {
	var refused refusal
	stream := c.messages.NewStreaming(e.ctx, params, option.WithMiddleware(refused.capture))
	defer func() { _ = stream.Close() }()
	var msg anthropic.Message
	stopped := false
	for !stopped && stream.Next() {
		ev := stream.Current()
		if err := msg.Accumulate(ev); err != nil {
			c.failed(e, err, refused)
			return
		}
		switch ev.Type {
		case "content_block_delta":
			if ev.Delta.Type == "text_delta" {
				e.send(Event{Kind: EventText, Text: ev.Delta.Text})
			}
		case "message_stop":
			stopped = true
		}
	}
	if err := stream.Err(); err != nil {
		c.failed(e, err, refused)
		return
	}
	if !stopped {
		c.failed(e, errCut, refused)
		return
	}
	var calls []ToolCall
	for _, block := range msg.Content {
		if block.Type != "tool_use" {
			continue
		}
		a, err := args(block.Input)
		if err != nil {
			c.failed(e, err, refused)
			return
		}
		calls = append(calls, ToolCall{ID: block.ID, Name: block.Name, Args: slices.Clone(a)})
	}
	in := msg.Usage.InputTokens + msg.Usage.CacheCreationInputTokens + msg.Usage.CacheReadInputTokens
	e.finish(calls, &Usage{InputTokens: int(in), OutputTokens: int(msg.Usage.OutputTokens)})
}

func (c *claude) failed(e emitter, err error, r refusal) {
	var ae *anthropic.Error
	if r.status == 0 && errors.As(err, &ae) {
		// Overloaded and unknown errors stay worth retrying.
		r = refusal{status: http.StatusInternalServerError, message: errorMessage([]byte(ae.RawJSON())), streamed: true}
		if s, ok := streamStatus[string(ae.Type())]; ok {
			r.status = s
		}
	}
	c.fail(e, err, r)
}
