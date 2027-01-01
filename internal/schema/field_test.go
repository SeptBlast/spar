package schema

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fieldDoc = `{"components":{"schemas":{
 "Widget":{"type":"object","description":"A widget.","x-kubernetes-group-version-kind":[{"group":"apps","version":"v1","kind":"Widget"}],
  "required":["spec"],"properties":{
   "spec":{"allOf":[{"$ref":"#/components/schemas/Spec"}],"description":"What is wanted."},
   "labels":{"type":"object","additionalProperties":{"type":"string","description":"A label."}},
   "port":{"x-kubernetes-int-or-string":true},
   "size":{"oneOf":[{"type":"string"},{"type":"number"}]},
   "open":{"type":"object","x-kubernetes-preserve-unknown-fields":true}}},
 "Spec":{"type":"object","description":"The spec type.","properties":{
   "items":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string","description":"Its id."}}}}}}
}}}`

func TestParsePath(t *testing.T) {
	got, err := ParsePath(`spec.items[0].a[]["b.c/d"]`)
	require.NoError(t, err)
	assert.Equal(t, []Segment{{Name: "spec"}, {Name: "items"}, {Index: true}, {Name: "a"}, {Index: true}, {Name: "b.c/d"}}, got)
	empty, err := ParsePath("")
	require.NoError(t, err)
	assert.Empty(t, empty)
	for _, bad := range []string{".a", "a.", "a..b", "a[x]", `a["b]`, "a]"} {
		_, err := ParsePath(bad)
		assert.Error(t, err, bad)
	}
}

func TestField(t *testing.T) {
	d, err := ParseDocument([]byte(fieldDoc))
	require.NoError(t, err)
	m := &Manifest{APIVersion: "apps/v1", Kind: "Widget"}
	at := func(path string) (Field, bool) {
		p, err := ParsePath(path)
		require.NoError(t, err)
		f, kind, found := d.Field(m, p)
		require.True(t, kind)
		return f, found
	}
	root, _ := at("")
	assert.Equal(t, "object", root.Type)
	assert.Equal(t, "A widget.", root.Description)
	assert.Contains(t, root.Fields, Child{Name: "spec", Type: "object", Description: "What is wanted.", Required: true})

	spec, _ := at("spec")
	assert.Equal(t, "What is wanted.", spec.Description, "the property's own text wins over the type's")
	assert.Equal(t, []Child{{Name: "items", Type: "array of object"}}, spec.Fields)

	for path, want := range map[string]string{
		"spec.items[3].id": "string", "labels": "map of string", "labels.team": "string",
		"port": "integer or string", "size": "string or number",
	} {
		f, found := at(path)
		assert.True(t, found, path)
		assert.Equal(t, want, f.Type, path)
	}
	for _, path := range []string{"nope", "spec.nope", "spec[0]", "open.anything", "spec.items.id"} {
		_, found := at(path)
		assert.False(t, found, path)
	}
	_, kind, _ := d.Field(&Manifest{APIVersion: "v1", Kind: "Gone"}, nil)
	assert.False(t, kind)
}
