// Package schema checks a manifest against the OpenAPI v3 schema a cluster
// serves, and reports problems by line and column. It reads only what it is
// given: fetching the schema and any guard belong to core.
//
// It reports what it is sure of: unknown fields, wrong types and missing
// required fields. Where a schema is open (no declared properties, preserved
// unknown fields) anything is accepted, and admission rules, formats and
// cross-field validation are left to the API server.
package schema

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	yamlv2 "go.yaml.in/yaml/v2"
	"go.yaml.in/yaml/v3"
)

// Severities of a Marker.
const (
	Error   = "error"
	Warning = "warning"
)

// maxMarkers bounds a report: a wrong kind would otherwise flag every line.
const maxMarkers = 100

// maxVisits bounds the values checked. Aliases make a short manifest expand
// into any number of them.
const maxVisits = 200_000

// truncated is the message of the marker saying not everything was checked.
const truncated = "validation truncated: the manifest expands to too many values"

// maxDepth bounds recursion through aliases and self-referencing schemas.
const maxDepth = 64

// Marker is one problem at a position of the manifest. Line and Column start
// at 1; EndColumn is exclusive.
type Marker struct {
	Line      int    `json:"line"`
	Column    int    `json:"column"`
	EndColumn int    `json:"endColumn"`
	Severity  string `json:"severity"`
	Message   string `json:"message"`
}

// Document is the schemas of one group and version, as served under
// /openapi/v3.
type Document struct {
	Components struct {
		Schemas map[string]*node `json:"schemas"`
	} `json:"components"`
}

// ParseDocument reads an OpenAPI v3 document.
func ParseDocument(b []byte) (*Document, error) {
	d := &Document{}
	if err := json.Unmarshal(b, d); err != nil {
		return nil, fmt.Errorf("read the OpenAPI schema: %w", err)
	}
	return d, nil
}

type node struct {
	Ref         string           `json:"$ref"`
	Type        string           `json:"type"`
	Format      string           `json:"format"`
	Properties  map[string]*node `json:"properties"`
	Additional  *additional      `json:"additionalProperties"`
	Items       *node            `json:"items"`
	Required    []string         `json:"required"`
	AllOf       []*node          `json:"allOf"`
	OneOf       []*node          `json:"oneOf"`
	AnyOf       []*node          `json:"anyOf"`
	Default     json.RawMessage  `json:"default"`
	Nullable    bool             `json:"nullable"`
	Description string           `json:"description"`

	IntOrString bool  `json:"x-kubernetes-int-or-string"`
	Preserve    bool  `json:"x-kubernetes-preserve-unknown-fields"`
	Embedded    bool  `json:"x-kubernetes-embedded-resource"`
	GVKs        []gvk `json:"x-kubernetes-group-version-kind"`
}

type gvk struct {
	Group   string `json:"group"`
	Version string `json:"version"`
	Kind    string `json:"kind"`
}

// additional is additionalProperties: a schema, or whether any are allowed.
type additional struct {
	schema  *node
	allowed bool
}

func (a *additional) UnmarshalJSON(b []byte) error {
	switch string(b) {
	case "true":
		a.allowed = true
		return nil
	case "false":
		return nil
	}
	a.allowed = true
	return json.Unmarshal(b, &a.schema)
}

// Manifest is a parsed YAML object.
type Manifest struct {
	APIVersion, Kind string
	root             *yaml.Node
}

var yamlLine = regexp.MustCompile(`line (\d+): (.*)`)

// ParseManifest reads the first YAML document of s, which is all Apply takes.
// The markers say why there is no manifest.
func ParseManifest(s string) (*Manifest, []Marker) {
	var doc yaml.Node
	err := yaml.NewDecoder(strings.NewReader(s)).Decode(&doc)
	if errors.Is(err, io.EOF) {
		err = nil // nothing but blanks and comments
	}
	if err != nil || len(doc.Content) == 0 {
		line, msg := 1, "the manifest is empty"
		if err != nil {
			msg = "invalid YAML: " + strings.TrimPrefix(err.Error(), "yaml: ")
			if m := yamlLine.FindStringSubmatch(err.Error()); m != nil {
				line, _ = strconv.Atoi(m[1])
				msg = "invalid YAML: " + m[2]
			}
		}
		return nil, []Marker{{Line: line, Column: 1, EndColumn: 2, Severity: Error, Message: msg}}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, []Marker{mark(root, Error, "the manifest is not an object")}
	}
	m := &Manifest{root: root}
	var markers []Marker
	for _, f := range []struct {
		name string
		into *string
	}{{"apiVersion", &m.APIVersion}, {"kind", &m.Kind}} {
		if v := value(root, f.name); v != nil && v.Kind == yaml.ScalarNode {
			*f.into = v.Value
		}
		if *f.into == "" {
			markers = append(markers, mark(root, Error, fmt.Sprintf("missing required field %q", f.name)))
		}
	}
	if len(markers) > 0 {
		return nil, markers
	}
	return m, nil
}

// GroupVersion splits the manifest's apiVersion.
func (m *Manifest) GroupVersion() (group, version string) {
	if g, v, ok := strings.Cut(m.APIVersion, "/"); ok {
		return g, v
	}
	return "", m.APIVersion
}

// value is the node of a mapping's key, or nil.
func value(mapping *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

// Validate checks the manifest against its kind's schema. found is false when
// d has none for it. It stops when ctx ends or the manifest expands past
// maxVisits, with what it has found and a marker saying so.
func (d *Document) Validate(ctx context.Context, m *Manifest) (markers []Marker, found bool) {
	group, version := m.GroupVersion()
	want := gvk{Group: group, Version: version, Kind: m.Kind}
	for name, s := range d.Components.Schemas {
		if slices.Contains(s.GVKs, want) {
			c := &checker{doc: d, ctx: ctx, builtin: builtin(name)}
			c.object(m.root, s, "", 0, true)
			if c.stopped {
				c.markers = append(c.markers, Marker{Line: 1, Column: 1, EndColumn: 2, Severity: Warning, Message: truncated})
			}
			slices.SortStableFunc(c.markers, func(a, b Marker) int {
				if a.Line != b.Line {
					return a.Line - b.Line
				}
				return a.Column - b.Column
			})
			return c.markers, true
		}
	}
	return nil, false
}

type checker struct {
	doc     *Document
	ctx     context.Context
	markers []Marker
	// builtin says that the kind is Kubernetes' own, not a custom resource.
	builtin bool
	visits  int
	stopped bool
}

// builtin reports whether a schema's name is one of Kubernetes' own types.
// Custom resources are named after their reversed group, which may itself end
// in k8s.io, so the whole prefix counts.
func builtin(name string) bool {
	for _, p := range []string{"io.k8s.api.", "io.k8s.apimachinery.", "io.k8s.apiextensions-apiserver.", "io.k8s.kube-aggregator."} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// visit counts one value and reports whether checking goes on.
func (c *checker) visit() bool {
	c.visits++
	if !c.stopped {
		c.stopped = c.visits > maxVisits || c.visits%1024 == 0 && c.ctx.Err() != nil
	}
	return !c.stopped
}

func (c *checker) add(at *yaml.Node, severity, format string, args ...any) {
	if len(c.markers) < maxMarkers {
		c.markers = append(c.markers, mark(at, severity, fmt.Sprintf(format, args...)))
	}
}

func mark(at *yaml.Node, severity, msg string) Marker {
	width := 1
	if at.Kind == yaml.ScalarNode && !strings.Contains(at.Value, "\n") {
		width = max(len([]rune(at.Value)), 1)
		if at.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0 {
			width += 2
		}
	}
	return Marker{Line: at.Line, Column: at.Column, EndColumn: at.Column + width, Severity: severity, Message: msg}
}

// resolve follows $ref and the single-entry allOf the API server wraps
// references in. It returns nil for a reference that leads nowhere.
func (d *Document) resolve(s *node) *node {
	for range maxDepth {
		switch {
		case s == nil:
			return nil
		case s.Ref != "":
			s = d.Components.Schemas[strings.TrimPrefix(s.Ref, "#/components/schemas/")]
		case len(s.AllOf) == 1 && s.Type == "" && s.Properties == nil:
			s = s.AllOf[0]
		default:
			return s
		}
	}
	return nil
}

// The type names of a YAML value, as OpenAPI has them.
const (
	tObject  = "object"
	tArray   = "array"
	tString  = "string"
	tInteger = "integer"
	tNumber  = "number"
	tBoolean = "boolean"
	tNull    = "null"
)

// typeOf is the type the API server receives for n. Plain scalars are read
// with the YAML 1.1 rules Apply converts with: "yes" and "on" are booleans.
func typeOf(n *yaml.Node) string {
	switch n.Kind {
	case yaml.MappingNode:
		return tObject
	case yaml.SequenceNode:
		return tArray
	}
	if n.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
		return tString
	}
	if n.Style&yaml.TaggedStyle != 0 {
		switch n.ShortTag() {
		case "!!int":
			return tInteger
		case "!!float":
			return tNumber
		case "!!bool":
			return tBoolean
		case "!!null":
			return tNull
		}
		return tString
	}
	var v any
	if err := yamlv2.Unmarshal([]byte(n.Value), &v); err != nil {
		return tString
	}
	switch v.(type) {
	case nil:
		return tNull
	case bool:
		return tBoolean
	case int, int64, uint64:
		return tInteger
	case float64:
		return tNumber
	}
	return tString
}

// integral reports whether a number's text has no fraction.
func integral(s string) bool {
	var f float64
	return yamlv2.Unmarshal([]byte(s), &f) == nil && f == math.Trunc(f) && math.Abs(f) < 1<<63
}

func accepts(want, got string) bool {
	return want == got || want == tNumber && got == tInteger
}

func (c *checker) value(n *yaml.Node, s *node, path string, depth int) {
	if !c.visit() {
		return
	}
	for n.Kind == yaml.AliasNode && depth < maxDepth {
		n, depth = n.Alias, depth+1
	}
	if s = c.doc.resolve(s); s == nil || depth >= maxDepth {
		return
	}
	got := typeOf(n)
	if got == tNull {
		return // the server drops nulls; required fields are checked apart
	}
	want := s.Type
	// Apply converts to JSON, where 3.0 and 1e3 are integers.
	if got == tNumber && (want == tInteger || s.IntOrString || s.Format == "int-or-string") && integral(n.Value) {
		got = tInteger
	}
	switch {
	case s.IntOrString || s.Format == "int-or-string":
		if got != tInteger && got != tString {
			c.add(n, Error, "%s must be an integer or a string, not %s", path, got)
		}
		return
	case want == "" && (len(s.OneOf) > 0 || len(s.AnyOf) > 0):
		var allowed []string
		for _, branch := range append(slices.Clone(s.OneOf), s.AnyOf...) {
			b := c.doc.resolve(branch)
			if b == nil || b.Type == "" || accepts(b.Type, got) {
				return
			}
			allowed = append(allowed, b.Type)
		}
		c.add(n, Error, "%s must be %s, not %s", path, strings.Join(allowed, " or "), got)
		return
	case want == "" && s.Properties != nil:
		want = tObject
	case want == "":
		return
	}
	if !accepts(want, got) {
		c.add(n, Error, "%s must be %s %s, not %s", path, article(want), want, got)
		return
	}
	switch got {
	case tObject:
		c.object(n, s, path, depth, false)
	case tArray:
		for i, item := range n.Content {
			c.value(item, s.Items, path+"["+strconv.Itoa(i)+"]", depth+1)
		}
	}
}

func article(t string) string {
	if strings.ContainsRune("aeio", rune(t[0])) {
		return "an"
	}
	return "a"
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// object checks a mapping's keys. root is the manifest itself, whose status
// Apply ignores.
func (c *checker) object(n *yaml.Node, s *node, path string, depth int, root bool) {
	// A schema without properties or additionalProperties is free-form.
	open := s.Preserve || s.Additional != nil && s.Additional.allowed ||
		s.Properties == nil && s.Additional == nil
	present := map[string]bool{}
	merged := false
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, v := n.Content[i], n.Content[i+1]
		if key.ShortTag() == "!!merge" {
			merged = true
			continue
		}
		if !c.visit() {
			return
		}
		name := key.Value
		present[name] = typeOf(v) != tNull || v.Kind == yaml.AliasNode
		if root && name == "status" {
			continue
		}
		switch prop, ok := s.Properties[name]; {
		case ok:
			if p := c.doc.resolve(prop); p != nil && p.Nullable {
				present[name] = true
			}
			c.value(v, prop, join(path, name), depth+1)
		case s.Additional != nil && s.Additional.schema != nil:
			c.value(v, s.Additional.schema, join(path, name), depth+1)
		case open, s.Embedded && (name == "apiVersion" || name == "kind" || name == "metadata"):
		default:
			c.add(key, Error, "unknown field %q", join(path, name))
		}
	}
	if merged {
		return // the merged keys may hold what is missing
	}
	at := n
	if len(n.Content) > 0 {
		at = n.Content[0]
	}
	for _, name := range s.Required {
		if !present[name] && !c.defaulted(s.Properties[name]) {
			c.add(at, Warning, "missing required field %q", join(path, name))
		}
	}
}

// defaulted reports whether the server fills in an absent field. It applies
// every default of a custom resource; the schemas of built-in types give
// required fields their zero value as a default, which does not count.
func (c *checker) defaulted(s *node) bool {
	if s == nil {
		return false
	}
	switch string(s.Default) {
	case "", "null":
		return false
	case `""`, "0", "false", "{}", "[]":
		return !c.builtin
	}
	return true
}
