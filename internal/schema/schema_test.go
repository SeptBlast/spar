package schema

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The shapes the API server serves: allOf-wrapped refs, int-or-string,
// quantities as oneOf, open maps and objects, preserved unknown fields.
const doc = `{"components":{"schemas":{
 "io.k8s.api.apps.v1.Widget":{"type":"object",
  "x-kubernetes-group-version-kind":[{"group":"apps","version":"v1","kind":"Widget"}],
  "required":["spec"],
  "properties":{
   "apiVersion":{"type":"string"},"kind":{"type":"string"},
   "metadata":{"allOf":[{"$ref":"#/components/schemas/Meta"}],"default":{}},
   "status":{"type":"object","properties":{"ready":{"type":"integer"}}},
   "spec":{"allOf":[{"$ref":"#/components/schemas/Spec"}],"default":{}}}},
 "Meta":{"type":"object","properties":{"name":{"type":"string"},"creationTimestamp":{"type":"string","format":"date-time"},"labels":{"type":"object","additionalProperties":{"type":"string","default":""}}}},
 "Spec":{"type":"object","required":["name","mode","size"],"properties":{
   "name":{"type":"string","default":""},
   "mode":{"type":"string","default":"auto"},
   "size":{"type":"integer"},
   "ratio":{"type":"number"},
   "paused":{"type":"boolean"},
   "port":{"x-kubernetes-int-or-string":true},
   "target":{"allOf":[{"$ref":"#/components/schemas/IntOrString"}]},
   "cpu":{"allOf":[{"$ref":"#/components/schemas/Quantity"}]},
   "raw":{"type":"object"},
   "open":{"type":"object","x-kubernetes-preserve-unknown-fields":true,"properties":{"known":{"type":"string"}}},
   "embedded":{"type":"object","x-kubernetes-embedded-resource":true,"properties":{"data":{"type":"string"}}},
   "items":{"type":"array","items":{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}}}},
 "IntOrString":{"type":"string","format":"int-or-string"},
 "Quantity":{"oneOf":[{"type":"string"},{"type":"number"}]}
}}}`

func validate(t *testing.T, manifest string) []Marker {
	t.Helper()
	d, err := ParseDocument([]byte(doc))
	require.NoError(t, err)
	m, markers := ParseManifest(manifest)
	if m == nil {
		return markers
	}
	markers, found := d.Validate(context.Background(), m)
	require.True(t, found)
	return markers
}

func messages(markers []Marker) []string {
	out := []string{}
	for _, m := range markers {
		out = append(out, m.Severity+" "+strconv.Itoa(m.Line)+":"+strconv.Itoa(m.Column)+" "+m.Message)
	}
	return out
}

const header = "apiVersion: apps/v1\nkind: Widget\n"

func TestValidObjectHasNoMarkers(t *testing.T) {
	assert.Empty(t, validate(t, header+`metadata:
  name: a
  labels: {tier: web}
  creationTimestamp:
spec:
  name: a
  size: 3
  ratio: 1
  paused: no
  port: http
  target: 80
  cpu: 0.5
  raw: {anything: [1, {a: b}]}
  open: {known: x, other: 1}
  embedded: {apiVersion: v1, kind: ConfigMap, metadata: {}, data: x}
  items: [{id: a}]
status:
  ready: "not checked: Apply ignores status"
  extra: 1
`))
}

func TestReportsUnknownFieldsWrongTypesAndMissingRequired(t *testing.T) {
	got := messages(validate(t, header+`metadata:
  name: a
  labels: {tier: 1}
spec:
  size: "3"
  replcas: 1
  paused: maybe
  port: true
  cpu: [1]
  open: {known: 2}
  items:
    - {nope: 1}
`))
	assert.Equal(t, []string{
		`error 5:18 metadata.labels.tier must be a string, not integer`,
		`warning 7:3 missing required field "spec.name"`,
		`error 7:9 spec.size must be an integer, not string`,
		`error 8:3 unknown field "spec.replcas"`,
		`error 9:11 spec.paused must be a boolean, not string`,
		`error 10:9 spec.port must be an integer or a string, not boolean`,
		`error 11:8 spec.cpu must be string or number, not array`,
		`error 12:17 spec.open.known must be a string, not integer`,
		`error 14:8 unknown field "spec.items[0].nope"`,
		`warning 14:8 missing required field "spec.items[0].id"`,
	}, got, "spec.mode has a default: the server fills it in")
}

func TestMarkerCoversTheToken(t *testing.T) {
	m := validate(t, header+"spec:\n  name: a\n  size: \"three\"\n")
	require.Len(t, m, 1)
	assert.Equal(t, Marker{Line: 5, Column: 9, EndColumn: 16, Severity: Error, Message: "spec.size must be an integer, not string"}, m[0])
}

// The scalar types are those Apply sends: it reads YAML 1.1.
func TestScalarsAreReadAsApplyReadsThem(t *testing.T) {
	assert.Empty(t, validate(t, header+"spec: {name: a, size: 0x1F, paused: on}\n"))
	assert.Len(t, validate(t, header+"spec: {name: yes, size: 1}\n"), 1)
}

func TestAliasesAndMergeKeys(t *testing.T) {
	assert.Empty(t, validate(t, header+"metadata: {name: &n a}\nspec: {name: *n, size: 1}\n"))
	assert.Empty(t, validate(t, header+"spec:\n  <<: {name: a, size: 1}\n"), "merged keys may hold what is missing")
}

func TestManifestProblems(t *testing.T) {
	for manifest, want := range map[string]string{
		"a: b\n  c: d\n":     "error 2:1 invalid YAML",
		"":                   "error 1:1 the manifest is empty",
		"- a\n":              "error 1:1 the manifest is not an object",
		"apiVersion: v1\n":   `error 1:1 missing required field "kind"`,
		"kind: Widget\n":     `error 1:1 missing required field "apiVersion"`,
		"spec:\n  - [a\n":    "invalid YAML",
		header:               `warning 1:1 missing required field "spec"`,
		header + "spec: 3\n": "spec must be an object, not integer",
	} {
		got := strings.Join(messages(validate(t, manifest)), "\n")
		assert.Contains(t, got, want, "%q", manifest)
	}
}

func TestUnknownKindIsNotFound(t *testing.T) {
	d, err := ParseDocument([]byte(doc))
	require.NoError(t, err)
	m, _ := ParseManifest("apiVersion: apps/v1\nkind: Gadget\n")
	_, found := d.Validate(context.Background(), m)
	assert.False(t, found)
}

func TestMarkersAreBounded(t *testing.T) {
	var b strings.Builder
	b.WriteString(header + "spec:\n  name: a\n  size: 1\n")
	for i := range 500 {
		b.WriteString("  f" + strconv.Itoa(i) + ": 1\n")
	}
	assert.Len(t, validate(t, b.String()), maxMarkers)
}

// Built-in schemas give required fields a zero default that fills nothing;
// a custom resource's defaults are all applied by the server.
func TestZeroDefaults(t *testing.T) {
	const tmpl = `{"components":{"schemas":{"NAME":{"type":"object",
	 "x-kubernetes-group-version-kind":[{"group":"g","version":"v1","kind":"K"}],
	 "required":["s","n","b","o","l","none"],
	 "properties":{"apiVersion":{"type":"string"},"kind":{"type":"string"},
	  "s":{"type":"string","default":""},"n":{"type":"integer","default":0},"b":{"type":"boolean","default":false},
	  "o":{"type":"object","default":{}},"l":{"type":"array","default":[]},"none":{"type":"string"}}}}}}`
	for name, want := range map[string]int{
		"io.k8s.api.g.v1.K":              6,
		"io.k8s.networking.gateway.v1.K": 1,
		"test.spar.v1.K":                 1,
	} {
		d, err := ParseDocument([]byte(strings.Replace(tmpl, "NAME", name, 1)))
		require.NoError(t, err)
		m, _ := ParseManifest("apiVersion: g/v1\nkind: K\n")
		markers, found := d.Validate(context.Background(), m)
		require.True(t, found)
		assert.Len(t, markers, want, name)
	}
}

func TestIntegralFloatsAreIntegers(t *testing.T) {
	assert.Empty(t, validate(t, header+"spec: {name: a, size: 3.0, port: 1e3}\n"))
	assert.Len(t, validate(t, header+"spec: {name: a, size: 3.5, port: 1.5}\n"), 2)
	assert.Len(t, validate(t, header+"spec: {name: 3.0, size: 1}\n"), 1)
}

// bomb is a few hundred bytes of aliases that expand to 10^9 values, against
// a schema that refers to itself, as CRD manifests' JSONSchemaProps does.
func bomb() (*Document, *Manifest) {
	d, err := ParseDocument([]byte(`{"components":{"schemas":{
	 "R":{"type":"object","x-kubernetes-group-version-kind":[{"group":"g","version":"v1","kind":"K"}],
	   "properties":{"apiVersion":{"type":"string"},"kind":{"type":"string"},"tree":{"$ref":"#/components/schemas/T"}}},
	 "T":{"type":"object","additionalProperties":{"$ref":"#/components/schemas/T"}}}}}`))
	if err != nil {
		panic(err)
	}
	y := "apiVersion: g/v1\nkind: K\ntree:\n  l0: &l0 {}\n"
	for i := 1; i <= 9; i++ {
		ref := "*l" + strconv.Itoa(i-1)
		var keys []string
		for k := range 10 {
			keys = append(keys, "k"+strconv.Itoa(k)+": "+ref)
		}
		y += "  l" + strconv.Itoa(i) + ": &l" + strconv.Itoa(i) + " {" + strings.Join(keys, ", ") + "}\n"
	}
	m, _ := ParseManifest(y + "  self: &s {x: *s, y: *s}\n")
	return d, m
}

func TestExpansionIsBounded(t *testing.T) {
	d, m := bomb()
	start := time.Now()
	markers, found := d.Validate(context.Background(), m)
	require.True(t, found)
	assert.Less(t, time.Since(start), 5*time.Second)
	require.NotEmpty(t, markers)
	assert.Equal(t, truncated, markers[len(markers)-1].Message)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	markers, _ = d.Validate(ctx, m)
	require.Len(t, markers, 1)
	assert.Equal(t, truncated, markers[0].Message)
}
