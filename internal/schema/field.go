package schema

import (
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Segment is one step of a field path: a field or map key, or a list item.
type Segment struct {
	Name  string
	Index bool
}

// pathStep is a name, a list index, or a quoted key holding dots or brackets.
var pathStep = regexp.MustCompile(`^(?:([^.\[\]"]+)|\[\d*\]|\[("(?:[^"\\]|\\.)*")\])`)

var errPath = errors.New("not a field path")

// ParsePath reads a path such as spec.containers[0].env or
// metadata.labels["app.kubernetes.io/name"]. "" is the whole document.
func ParsePath(path string) ([]Segment, error) {
	var out []Segment
	for rest := path; rest != ""; {
		if len(out) > 0 && rest[0] != '[' {
			if rest[0] != '.' || len(rest) == 1 || rest[1] == '[' {
				return nil, errPath
			}
			rest = rest[1:]
		}
		m := pathStep.FindStringSubmatch(rest)
		if m == nil {
			return nil, errPath
		}
		switch {
		case m[1] != "":
			out = append(out, Segment{Name: m[1]})
		case m[2] != "":
			var key string
			if err := json.Unmarshal([]byte(m[2]), &key); err != nil {
				return nil, errPath
			}
			out = append(out, Segment{Name: key})
		default:
			out = append(out, Segment{Index: true})
		}
		rest = rest[len(m[0]):]
	}
	return out, nil
}

// Field is what a schema says about one field.
type Field struct {
	Type        string
	Description string
	// Fields are the declared fields of an object, or of a list's items.
	Fields []Child
}

// Child is a declared field of a Field.
type Child struct {
	Name, Type, Description string
	Required                bool
}

// Field looks up the field at path of m's kind. kind is false when d has no
// schema for the kind, and found when the schema does not declare the field.
func (d *Document) Field(m *Manifest, path []Segment) (f Field, kind, found bool) {
	group, version := m.GroupVersion()
	want := gvk{Group: group, Version: version, Kind: m.Kind}
	var s *node
	for _, candidate := range d.Components.Schemas {
		if slices.Contains(candidate.GVKs, want) {
			s = candidate
			break
		}
	}
	if s == nil {
		return Field{}, false, false
	}
	for _, seg := range path {
		p := d.resolve(s)
		switch {
		case p == nil:
			return Field{}, true, false
		case seg.Index:
			s = p.Items
		case p.Properties[seg.Name] != nil:
			s = p.Properties[seg.Name]
		case p.Additional != nil:
			s = p.Additional.schema
		default:
			s = nil
		}
		if s == nil {
			return Field{}, true, false
		}
	}
	f = Field{Type: d.typeName(s, 0), Description: d.description(s)}
	of := d.resolve(s)
	if of != nil && of.Items != nil {
		of = d.resolve(of.Items)
	}
	if of != nil {
		for _, name := range slices.Sorted(maps.Keys(of.Properties)) {
			p := of.Properties[name]
			f.Fields = append(f.Fields, Child{Name: name, Type: d.typeName(p, 0), Description: d.description(p), Required: slices.Contains(of.Required, name)})
		}
	}
	return f, true, true
}

// description is the text of s, else of the type it refers to.
func (d *Document) description(s *node) string {
	if s != nil && s.Description != "" {
		return s.Description
	}
	if r := d.resolve(s); r != nil {
		return r.Description
	}
	return ""
}

func (d *Document) typeName(s *node, depth int) string {
	s = d.resolve(s)
	switch {
	case s == nil || depth >= maxDepth:
		return "any"
	case s.IntOrString || s.Format == "int-or-string":
		return "integer or string"
	case s.Type == tArray:
		return "array of " + d.typeName(s.Items, depth+1)
	case s.Additional != nil && s.Additional.schema != nil:
		return "map of " + d.typeName(s.Additional.schema, depth+1)
	case s.Type != "":
		return s.Type
	case s.Properties != nil:
		return tObject
	}
	var branches []string
	for _, b := range append(slices.Clone(s.OneOf), s.AnyOf...) {
		if b := d.resolve(b); b != nil && b.Type != "" {
			branches = append(branches, b.Type)
		}
	}
	if len(branches) == 0 {
		return "any"
	}
	return strings.Join(branches, " or ")
}
