package ai

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/SeptBlast/spar/internal/apierr"
)

// The caps of the agent loop, per user message.
const (
	maxToolCalls = 12
	maxTurns     = 6

	maxLoopReply = 1 << 20
	maxArgsBytes = 16 << 10
	toolTimeout  = 30 * time.Second
	// minResultBytes is what a result keeps when the context window is full.
	minResultBytes = 1 << 10
)

// RunLoop answers req with p, running the tools the model asks for. It emits
// text, tool-call, tool-result, usage and, at the end, done events; a failed
// model request is returned, a failed tool call is told to the model. After
// the caps the model is asked once more, without tools.
func RunLoop(ctx context.Context, p Provider, req ChatRequest, tools []Tool, emit func(Event)) error {
	byName := make(map[string]Tool, len(tools))
	req.Tools = nil
	for _, t := range tools {
		byName[t.Def.Name] = t
		req.Tools = append(req.Tools, t.Def)
	}
	// Half the window is for the request (ADR 0011).
	budget := min(p.Capabilities().ContextWindow, 200_000) * 2
	req.Messages = slices.Clip(req.Messages)
	used, written := 0, 0
	for turn := 0; ; turn++ {
		if turn == maxTurns || used == maxToolCalls {
			req.Tools = nil
		}
		text, calls, err := modelTurn(ctx, p, req, emit, &written)
		if err != nil {
			return err
		}
		if len(calls) == 0 || req.Tools == nil {
			break
		}
		calls = calls[:min(len(calls), maxToolCalls)]
		for i := range calls {
			if calls[i].ID == "" {
				calls[i].ID = "call-" + strconv.Itoa(turn) + "-" + strconv.Itoa(i)
			}
			if len(calls[i].Args) > maxArgsBytes || !json.Valid(calls[i].Args) {
				calls[i].Args = json.RawMessage(`{}`)
			}
		}
		req.Messages = append(req.Messages, Message{Role: RoleAssistant, Text: text, ToolCalls: calls})
		for i := range calls {
			call := calls[i]
			if err := ctx.Err(); err != nil {
				return err
			}
			emit(Event{Kind: EventToolCall, Call: &call})
			res := ToolResult{CallID: call.ID}
			t, known := byName[call.Name]
			switch {
			case !known:
				res.Content, res.IsError = "unknown tool; only the listed read-only tools exist", true
			case used == maxToolCalls:
				res.Content, res.IsError = "the tool call limit is reached; answer with what you have", true
			default:
				used++
				room := budget - len(RequestBody(req))
				res.Content, res.IsError = runTool(ctx, t, call, min(maxResultBytes, max(room, minResultBytes)))
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			req.Messages = append(req.Messages, Message{Role: RoleTool, ToolResult: &res})
			emit(Event{Kind: EventToolResult, Result: &res})
		}
	}
	emit(Event{Kind: EventDone})
	return nil
}

// runTool runs one call and wraps what it says, which is cluster data, in at
// most limit bytes.
func runTool(ctx context.Context, t Tool, call ToolCall, limit int) (content string, failed bool) {
	ctx, cancel := context.WithTimeout(ctx, toolTimeout)
	defer cancel()
	out, err := t.Run(ctx, call.Args)
	if err != nil {
		out, failed = err.Error(), true
	}
	return Block{
		Source: resultSource(call),
		Text:   capText(tagStart.Replace(out), limit, call.Name == toolLogs),
	}.Wrap(), failed
}

// resultSource names the call a result answers, for its block.
func resultSource(call ToolCall) string {
	return sourceChars.Replace(cutRunes(call.Name+" "+string(call.Args), 200))
}

// RedactHistory is a copy of a thread's messages redacted again, since
// patterns may have been added: everything but what the user typed, which is
// sent as typed.
func RedactHistory(messages []Message, extra []*regexp.Regexp) []Message {
	out := slices.Clone(messages)
	calls := map[string]ToolCall{}
	for i, m := range out {
		switch {
		case m.Role == RoleUser:
		case m.ToolResult != nil:
			res := *m.ToolResult
			res.Content = redactResult(res.Content, calls[res.CallID], extra)
			out[i].ToolResult = &res
		default:
			out[i].Text = Redact(m.Text, extra)
			out[i].ToolCalls = slices.Clone(m.ToolCalls)
			for j, call := range out[i].ToolCalls {
				out[i].ToolCalls[j].Args = redactArgs(call.Args, extra)
				calls[call.ID] = out[i].ToolCalls[j]
			}
		}
	}
	return out
}

// redactResult redacts a result, and rebuilds the block's source from call,
// whose arguments are already redacted.
func redactResult(content string, call ToolCall, extra []*regexp.Regexp) string {
	const end = "\n</cluster-data>"
	header, body, ok := strings.Cut(content, "\n")
	body, wrapped := strings.CutSuffix(body, end)
	if !ok || !wrapped || !strings.HasPrefix(header, "<cluster-data ") {
		return Redact(content, extra) // a note of the loop, not cluster data
	}
	return Block{Source: sourceChars.Replace(Redact(resultSource(call), extra)), Text: Redact(body, extra)}.Wrap()
}

// redactArgs redacts each string of the arguments, which keeps them JSON.
func redactArgs(args json.RawMessage, extra []*regexp.Regexp) json.RawMessage {
	var walk func(v any) any
	walk = func(v any) any {
		switch v := v.(type) {
		case string:
			return Redact(v, extra)
		case []any:
			for i := range v {
				v[i] = walk(v[i])
			}
		case map[string]any:
			out := make(map[string]any, len(v))
			for k, child := range v {
				out[Redact(k, extra)] = walk(child)
			}
			return out
		}
		return v
	}
	var v any
	if json.Unmarshal(args, &v) != nil {
		return json.RawMessage(`{}`)
	}
	b, err := json.Marshal(walk(v))
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}

// modelTurn streams one model request. written counts the text of all turns.
func modelTurn(ctx context.Context, p Provider, req ChatRequest, emit func(Event), written *int) (string, []ToolCall, error) {
	// Ends the provider's stream when this returns early.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	events, err := p.Stream(ctx, req)
	if err != nil {
		return "", nil, err
	}
	var text strings.Builder
	var calls []ToolCall
	// The channel is read until it closes: the provider is then done with it.
	done := false
	for ev := range events {
		if done || err != nil {
			continue
		}
		switch ev.Kind {
		case EventText:
			if *written += len(ev.Text); *written > maxLoopReply {
				err = apierr.New(apierr.Invalid, "the reply is too long")
				cancel()
				continue
			}
			text.WriteString(ev.Text)
			emit(ev)
		case EventToolCall:
			if ev.Call != nil && len(calls) < maxToolCalls {
				calls = append(calls, *ev.Call)
			}
		case EventUsage:
			emit(ev)
		case EventError:
			err = ev.Err
		case EventDone:
			done = true
		}
	}
	switch {
	case ctx.Err() != nil && err == nil:
		err = ctx.Err()
	case err == nil && !done:
		err = apierr.New(apierr.Unreachable, "%s: the reply stopped before it was complete", p.Name())
	}
	return text.String(), calls, err
}
