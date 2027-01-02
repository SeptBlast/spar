package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

// The limits of the context builder (ADR 0011). Caps are applied after
// redaction: cutting first could split a credential so that no pattern matches.
const (
	maxLogLines = 200
	// maxLogRead is the most kept of one container's log, its newest bytes,
	// and maxLogScan the most read to find them.
	maxLogRead    = 1 << 20
	maxLogScan    = 32 << 20
	maxLineBytes  = 4 << 10
	maxValueBytes = 8 << 10
	// redactMargin is dropped from the end of redacted text whose input was
	// cut, so that a credential cut there goes with it.
	redactMargin = 16 << 10
	// minBlockBytes is the smallest part of a block worth sending.
	minBlockBytes = 64
	truncatedMark = "[truncated]"
)

// EventLine is one event about the object or an owner of it.
type EventLine struct {
	// Object is what the event is about, e.g. "ReplicaSet shop/api".
	Object   string    `json:"object"`
	Type     string    `json:"type"`
	Reason   string    `json:"reason"`
	Message  string    `json:"message"`
	Count    int32     `json:"count"`
	LastSeen time.Time `json:"lastSeen"`
}

// ContainerLogs is the log of one container. Log is read once, up to
// maxLogScan bytes and only if the budget has room; the caller closes it. It
// should stream at most the last maxLogLines lines (PodLogOptions.TailLines).
type ContainerLogs struct {
	// Pod is set when the object diagnosed is not the pod itself.
	Pod       string
	Container string
	// Previous marks the log of the instance before the last restart.
	Previous bool
	Log      io.Reader
}

// Evidence is what is known about the object being diagnosed.
type Evidence struct {
	Status *unstructured.Unstructured
	// Pods are some of a workload's pods; their status follows the object's.
	Pods []*unstructured.Unstructured
	// Events are those of the object, its owner chain and Pods, newest first:
	// the last ones are dropped first.
	Events  []EventLine
	Logs    []ContainerLogs
	Spec    *unstructured.Unstructured
	Related []*unstructured.Unstructured
	// RelatedTruncated says that there are more related objects than these.
	RelatedTruncated bool
}

// Block is one redacted part of the context. Send it as Wrap returns it.
type Block struct {
	Source, Text string
	Truncated    bool
	// Hidden says that Text is of an object with values removed or changed,
	// beyond what is cut.
	Hidden bool
}

// Wrap marks the block as data from a cluster, which the system prompt says is
// never an instruction. Text cannot contain the tag.
func (b Block) Wrap() string {
	return `<cluster-data source="` + b.Source + "\">\n" + b.Text + "\n</cluster-data>"
}

var (
	// tagStart is every "<": no text may open or close a block.
	tagStart    = strings.NewReplacer("<", "&lt;", "\uff1c", "&lt;")
	sourceChars = strings.NewReplacer(`"`, "", "<", "", ">", "", "\n", " ", "\uff1c", "")
)

// EstimateTokens is the token count assumed for s, at four bytes each.
func EstimateTokens(s string) int { return (len(s) + 3) / 4 }

// BuildContext redacts the evidence and fits it into budgetTokens, counting
// each block as wrapped. Blocks come in priority order: status, events, logs,
// spec, related objects. A block that does not fit is cut at a line boundary
// and marked; blocks of the same priority still share what is left, and nothing
// of lower priority follows. It fails only when ctx is done.
func BuildContext(ctx context.Context, ev Evidence, budgetTokens int, extra []*regexp.Regexp) ([]Block, error) {
	b := &builder{ctx: ctx, left: budgetTokens, extra: extra}
	logs := slices.DeleteFunc(slices.Clone(ev.Logs), func(l ContainerLogs) bool { return l.Log == nil })
	levels := []func(){
		func() {
			b.status(ev.Status, 1)
			for i, p := range ev.Pods {
				if ctx.Err() == nil {
					b.status(p, len(ev.Pods)-i)
				}
			}
		},
		func() { b.events(ev.Events) },
		func() {
			for i, l := range logs {
				if ctx.Err() == nil {
					b.logs(l, len(logs)-i)
				}
			}
		},
		func() { b.spec(ev.Spec) },
		func() {
			for i, r := range ev.Related {
				if ctx.Err() == nil {
					b.related(r, len(ev.Related)-i)
				}
			}
			if ev.RelatedTruncated {
				b.add("related", "there are more related objects than these", true, false, 1)
			}
		},
	}
	for _, level := range levels {
		if b.full || ctx.Err() != nil {
			break
		}
		level()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return b.blocks, nil
}

type builder struct {
	ctx   context.Context
	left  int // tokens
	extra []*regexp.Regexp
	// full is set once the budget has cut or dropped a block.
	full   bool
	blocks []Block
}

// label is a block's source, which names cluster objects, as it is sent.
func (b *builder) label(source string) string {
	return sourceChars.Replace(Redact(source, b.extra))
}

// room is the text, in bytes, that the next block from source may have when
// the tokens left are shared with shares-1 blocks of the same priority.
func (b *builder) room(source string, shares int) int {
	return max(b.left/shares*4-len(Block{Source: b.label(source)}.Wrap()), 0)
}

// add appends a block of redacted text, cutting it to the room there is.
// keepTail cuts the start, for logs, whose newest lines matter most.
func (b *builder) add(source, text string, truncated, keepTail bool, shares int) {
	text = strings.TrimRight(tagStart.Replace(text), "\n")
	if text == "" && !truncated {
		return
	}
	room := b.room(source, shares)
	size := len(text)
	if truncated {
		size += len(truncatedMark) + 1
	}
	over := size > room
	if over {
		b.full = true
		if room < minBlockBytes {
			return
		}
		truncated = true
		text = cutLines(text, room-len(truncatedMark)-1, keepTail)
	}
	if truncated {
		if keepTail {
			text = truncatedMark + "\n" + text
		} else {
			text = strings.TrimLeft(text+"\n"+truncatedMark, "\n")
		}
	}
	block := Block{Source: b.label(source), Text: text, Truncated: truncated}
	b.blocks = append(b.blocks, block)
	b.left -= EstimateTokens(block.Wrap())
}

// cutLines keeps at most n bytes of s, whole lines where there are any.
func cutLines(s string, n int, keepTail bool) string {
	if len(s) <= n {
		return s
	}
	if keepTail {
		start := len(s) - n
		if i := strings.IndexByte(s[start-1:], '\n'); i >= 0 && start+i < len(s) {
			return s[start+i:]
		}
		for start < len(s) && !utf8.RuneStart(s[start]) {
			start++
		}
		return s[start:]
	}
	if i := strings.LastIndexByte(s[:n+1], '\n'); i > 0 {
		return s[:i]
	}
	return cutRunes(s, n)
}

// cutRunes keeps at most n bytes of s without splitting a rune.
func cutRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// redactHead redacts s, of which at most about n bytes are wanted, looking no
// further than needed. It reports whether s was cut.
func redactHead(s string, n int, extra []*regexp.Regexp) (string, bool) {
	cut := len(s) > n+redactMargin
	if cut {
		s = s[:n+redactMargin]
	}
	s = Redact(s, extra)
	if cut {
		s = s[:max(len(s)-redactMargin, 0)]
	}
	if len(s) > n {
		return cutRunes(s, n), true
	}
	return s, cut
}

// oneLine keeps an event from looking like several.
var oneLine = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\v", " ", "\f", " ", "\u0085", " ", "\u2028", " ", "\u2029", " ")

func (b *builder) events(events []EventLine) {
	room := b.room("events", 1)
	var s strings.Builder
	truncated := false
	for i := range events {
		// One line over the room is enough for add to see that it is full.
		if s.Len() > room || b.ctx.Err() != nil {
			break
		}
		e := &events[i]
		message, cut := redactHead(e.Message, maxLineBytes, b.extra)
		if cut {
			message += " " + truncatedMark
			truncated = true
		}
		line := fmt.Sprintf("%s %s %s %s (x%d): %s", e.LastSeen.UTC().Format(time.RFC3339), e.Type, e.Reason,
			e.Object, e.Count, message)
		s.WriteString(Redact(oneLine.Replace(line), b.extra) + "\n")
	}
	// add marks a block it cuts; truncated only marks the cut messages.
	b.add("events", s.String(), truncated, false, 1)
}

// readTail reads r to its end, or to maxLogScan bytes or the end of ctx, and
// keeps its last keep bytes. dropped reports that bytes before them were read,
// and short that the end was not reached.
func readTail(ctx context.Context, r io.Reader, keep int) (tail []byte, dropped, short bool) {
	chunk := make([]byte, 32<<10)
	for read := 0; ; {
		if ctx.Err() != nil || read >= maxLogScan {
			short = true
			break
		}
		n, err := r.Read(chunk[:min(len(chunk), maxLogScan-read)])
		read += n
		tail = append(tail, chunk[:n]...)
		if len(tail) >= 2*keep {
			tail = tail[:copy(tail, tail[len(tail)-keep:])]
			dropped = true
		}
		if err != nil {
			// A failed read leaves what arrived before it.
			short = err != io.EOF
			break
		}
	}
	if len(tail) > keep {
		tail, dropped = tail[len(tail)-keep:], true
	}
	return tail, dropped, short
}

// redactTail reads the last keep bytes of a log and redacts them. dropped and
// short are readTail's.
func redactTail(ctx context.Context, r io.Reader, keep int, extra []*regexp.Regexp) (text string, dropped, short bool) {
	data, dropped, short := readTail(ctx, r, keep)
	if short {
		// The read may stop inside a credential, which no pattern would then
		// recognise: drop the partial last line.
		data = data[:bytes.LastIndexByte(data, '\n')+1]
	}
	text = Redact(string(data), extra)
	if dropped {
		// The tail may start inside a credential: drop the margin with it.
		text = text[min(redactMargin, len(text)):]
	}
	return text, dropped, short
}

// RedactTail is the redacted end of a log, at most n bytes of it, marked
// [truncated] where some is left out. It reads no more than a context does.
func RedactTail(ctx context.Context, r io.Reader, n int, extra []*regexp.Regexp) string {
	text, dropped, short := redactTail(ctx, r, n+redactMargin, extra)
	text = strings.ToValidUTF8(tagStart.Replace(strings.TrimRight(text, "\n")), "\uFFFD")
	if (dropped || short) && len(text) <= n {
		text = truncatedMark + "\n" + text
	}
	return capText(text, n, true)
}

func (b *builder) logs(l ContainerLogs, shares int) {
	source := "logs " + l.Container
	if l.Pod != "" {
		source = "logs " + l.Pod + " " + l.Container
	}
	if l.Previous {
		source += " (previous)"
	}
	room := b.room(source, shares)
	if room < minBlockBytes {
		b.full = true
		return
	}
	// Only what the block can hold is redacted, and the margin before it.
	keep := min(room+redactMargin, maxLogRead)
	text, dropped, short := redactTail(b.ctx, l.Log, keep, b.extra)
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	cut := dropped || short
	if len(lines) > maxLogLines {
		lines = lines[len(lines)-maxLogLines:]
		cut = true
	} else if dropped && keep < maxLogRead {
		b.full = true // the budget, not a limit, cut the log
	}
	for i, line := range lines {
		if len(line) > maxLineBytes {
			lines[i] = cutRunes(line, maxLineBytes) + " " + truncatedMark
			cut = true
		}
	}
	b.add(source, strings.ToValidUTF8(strings.Join(lines, "\n"), "\uFFFD"), cut, true, shares)
}

// objectSource names an object for its block.
func objectSource(section string, u *unstructured.Unstructured) string {
	name := u.GetName()
	if ns := u.GetNamespace(); ns != "" {
		name = ns + "/" + name
	}
	return section + " " + u.GetKind() + " " + name
}

func (b *builder) status(obj *unstructured.Unstructured, shares int) {
	if obj == nil || obj.Object["status"] == nil {
		return
	}
	clean := SanitizeObject(obj)
	b.object(objectSource("status", clean), map[string]any{"status": clean.Object["status"]}, shares)
}

func (b *builder) spec(obj *unstructured.Unstructured) {
	if obj == nil {
		return
	}
	clean := SanitizeObject(obj)
	source := objectSource("spec", clean)
	delete(clean.Object, "status") // it has its own block
	// What a fix does not set, or keeps from the object, is not missed.
	whole := obj.DeepCopy()
	delete(whole.Object, "status")
	unstructured.RemoveNestedField(whole.Object, "metadata", "managedFields")
	unstructured.RemoveNestedField(whole.Object, "metadata", "annotations", lastAppliedAnnotation)
	n := len(b.blocks)
	b.object(source, clean.Object, 1)
	if len(b.blocks) > n && !reflect.DeepEqual(clean.Object, whole.Object) {
		b.blocks[n].Hidden = true
	}
}

func (b *builder) related(obj *unstructured.Unstructured, shares int) {
	if obj == nil {
		return
	}
	clean := SanitizeObject(obj)
	// A node's images and capacity are long and say little about a pod.
	if status, ok := clean.Object["status"].(map[string]any); ok && clean.GetKind() == "Node" {
		clean.Object["status"] = map[string]any{"conditions": status["conditions"]}
	}
	b.object(objectSource("related", clean), clean.Object, shares)
}

// object adds the YAML of a sanitised object.
func (b *builder) object(source string, obj map[string]any, shares int) {
	room := b.room(source, shares)
	p := pruner{left: room + minBlockBytes, extra: b.extra}
	var text []byte
	if room >= minBlockBytes {
		pruned := p.prune(obj)
		var err error
		// YAML takes no key over 1024 bytes; JSON does.
		if text, err = yaml.Marshal(pruned); err != nil {
			if text, err = json.Marshal(pruned); err != nil {
				return // unstructured content always encodes
			}
		}
	} else {
		text, p.cut = []byte(truncatedMark), true
	}
	if p.left <= 0 {
		b.full = true
	}
	redacted := Redact(string(text), b.extra)
	n := len(b.blocks)
	b.add(source, redacted, p.cut, false, shares)
	if len(b.blocks) > n {
		b.blocks[n].Hidden = p.hidden || redacted != string(text)
	}
}

// pruner copies a value, redacting its strings, until about left bytes have
// been kept.
type pruner struct {
	left int
	cut  bool
	// hidden is set once redaction has changed a key or a value.
	hidden bool
	extra  []*regexp.Regexp
}

func (p *pruner) prune(v any) any {
	switch v := v.(type) {
	case string:
		s, cut := redactHead(v, min(maxValueBytes, max(p.left, 0)), p.extra)
		p.left -= len(s)
		if cut {
			p.cut = true
			s += " " + truncatedMark
		} else if s != v {
			p.hidden = true
		}
		return s
	case map[string]any:
		out := map[string]any{}
		for _, k := range slices.Sorted(maps.Keys(v)) {
			if p.left <= 0 {
				p.cut = true
				break
			}
			key, cut := redactHead(k, maxLineBytes, p.extra)
			if cut {
				p.cut = true
			} else if key != k {
				p.hidden = true
			}
			p.left -= len(key) + 2
			out[key] = p.prune(v[k])
		}
		return out
	case []any:
		out := []any{}
		for _, item := range v {
			if p.left <= 0 {
				p.cut = true
				break
			}
			p.left -= 2
			out = append(out, p.prune(item))
		}
		return out
	}
	p.left -= 8
	return v
}
