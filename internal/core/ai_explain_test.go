package core

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	k8sschema "k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/openapi"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/ai"
	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

// fakeOpenAPI serves one document per path, e.g. "apis/apps/v1".
type fakeOpenAPI map[string]string

func (f fakeOpenAPI) Paths() (map[string]openapi.GroupVersion, error) {
	out := map[string]openapi.GroupVersion{}
	for path, doc := range f {
		out[path] = fakeGroupVersion{path: path, doc: doc}
	}
	return out, nil
}

type fakeGroupVersion struct{ path, doc string }

func (g fakeGroupVersion) Schema(string) ([]byte, error) { return []byte(g.doc), nil }
func (g fakeGroupVersion) ServerRelativeURL() string     { return g.path }

var explainSchemas = fakeOpenAPI{
	"apis/apps/v1": `{"components":{"schemas":{
 "io.k8s.api.apps.v1.Deployment":{"type":"object","description":"A Deployment.","x-kubernetes-group-version-kind":[{"group":"apps","version":"v1","kind":"Deployment"}],
  "properties":{"spec":{"type":"object","properties":{"template":{"type":"object","properties":{"spec":{"type":"object","properties":{
   "containers":{"type":"array","items":{"type":"object","properties":{
    "resources":{"type":"object","description":"Compute Resources required by this container."}}}}}}}}}}}}}}}`,
	"apis/example.com/v1": `{"components":{"schemas":{
 "com.example.v1.Widget":{"type":"object","x-kubernetes-group-version-kind":[{"group":"example.com","version":"v1","kind":"Widget"}],
  "properties":{"spec":{"type":"object","properties":{"colour":{"type":"string","description":"Paint <to> use."}}}}}}}}`,
}

var deployGVR = resources.GVR{Group: "apps", Version: "v1", Resource: "deployments"}

// explainFixture has a Deployment, a Widget (a custom resource) and their
// schemas, on every cluster.
func explainFixture(t *testing.T) (*fixture, *scriptedAI) {
	t.Helper()
	deploy := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": "web", "namespace": "default", "resourceVersion": "5"},
		"spec":     map[string]any{"replicas": int64(2)},
	}}
	secret := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"name": "s1", "namespace": "default", "resourceVersion": "3", "annotations": map[string]any{
			"example.com/copy": "zq81-kfj-lmv",
			lastApplied:        `{"kind":"Secret","stringData":{"pin":"zq81-kfj-lmv"}}`,
		}},
		"data": map[string]any{"pin": "enE4MS1rZmotbG12"},
	}}
	f := newFixture(t, configMap("cm1", "default", "5"), deploy, widget("w1", "default", "1"), secret)
	for _, c := range f.clusters {
		c.disc.oapi = explainSchemas
		c.disc.add(&metav1.APIResourceList{GroupVersion: "apps/v1", APIResources: []metav1.APIResource{{Name: "deployments", Kind: "Deployment", Namespaced: true, Verbs: lw}}})
		c.disc.add(&metav1.APIResourceList{GroupVersion: "example.com/v1", APIResources: []metav1.APIResource{{Name: "widgets", Kind: "Widget", Namespaced: true, Verbs: lw}}})
	}
	f.core.aiKeys = &fakeSecrets{values: map[string]string{}}
	model := &scriptedAI{events: textReply("It limits CPU."), cancelled: make(chan struct{})}
	f.core.newAI = func(config.AIProvider, string) (ai.Provider, error) { return model, nil }
	saveAI(t, f, config.AI{Providers: []config.AIProvider{{Name: "p", Kind: "openaicompat", BaseURL: "http://localhost:1/v1", Model: "m"}}})
	f.audit.reset()
	return f, model
}

var (
	deployRef   = stream.ObjectRef{Cluster: "dev", GVR: deployGVR, Namespace: "default", Name: "web"}
	aiSecretRef = stream.ObjectRef{Cluster: "dev", GVR: secretGVR, Namespace: "default", Name: "s1"}
	widgetRef   = stream.ObjectRef{Cluster: "dev", GVR: widgetGVR, Namespace: "default", Name: "w1"}
)

func explain(ref stream.ObjectRef, path string) AIRequest {
	return AIRequest{Feature: "explain", Object: &ref, Text: path}
}

func TestExplain_GroundsInSchema(t *testing.T) {
	f, model := explainFixture(t)
	sent := func(req AIRequest) string {
		t.Helper()
		preview, err := f.core.PreviewAI(context.Background(), req)
		require.NoError(t, err)
		return preview.Body
	}

	body := sent(explain(deployRef, "spec.template.spec.containers[].resources"))
	assert.Contains(t, body, "field: spec.template.spec.containers[].resources")
	assert.Contains(t, body, "type: object")
	assert.Contains(t, body, "Compute Resources required by this container.")
	assert.Contains(t, body, `<cluster-data source="schema">`)
	assert.Contains(t, body, "replicas: 2", "the object is context")

	body = sent(explain(widgetRef, "spec.colour"))
	assert.Contains(t, body, "type: string")
	assert.Contains(t, body, "Paint &lt;to> use.", "a CRD's own text, which cannot open a tag")

	body = sent(explain(deployRef, "spec.nope"))
	assert.Contains(t, body, "unknown: the schema does not declare this field")

	body = sent(explain(deployRef, ""))
	assert.Contains(t, body, "the whole document")
	assert.Contains(t, body, "A Deployment.")

	body = sent(explain(aiRef, "data"))
	assert.Contains(t, body, "unknown: the cluster serves no schema for v1")
	assert.Empty(t, model.requests(), "previews send nothing")

	events := runAIToEnd(t, f, explain(deployRef, "spec"))
	require.Len(t, model.requests(), 1)
	assert.Equal(t, "It limits CPU.", events[1].Text)
	entries := f.audit.all()
	require.Len(t, entries, 1)
	assert.Equal(t, "explain", entries[0].Feature)

	_, err := f.core.StartAI(context.Background(), explain(deployRef, "spec..x"))
	require.Error(t, err)
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	setPolicy(t, f, "dev", config.AIPolicyOff)
	_, err = f.core.StartAI(context.Background(), explain(deployRef, "spec"))
	require.Error(t, err)
	assert.Equal(t, apierr.Forbidden, codeOf(t, err))
}

func TestExplain_PreviewOfDiagnoseIsNotAnExplain(t *testing.T) {
	f, _ := explainFixture(t)
	preview, err := f.core.PreviewAI(context.Background(), diagnose(deployRef))
	require.NoError(t, err)
	req := explain(deployRef, "")
	req.PreviewID = preview.PreviewID
	assertExpired(t, f, req)
}

// fixFor runs a diagnosis whose reply suggests patch and returns the answer.
func fixFor(t *testing.T, f *fixture, model *scriptedAI, ref stream.ObjectRef, patch string) *AIAnswer {
	t.Helper()
	block, err := json.Marshal(map[string]any{"likelyCause": "c", "patch": patch})
	require.NoError(t, err)
	model.events = textReply("See.\n```json\n" + string(block) + "\n```")
	for _, e := range runAIToEnd(t, f, diagnose(ref)) {
		if e.Kind == aiAnswer {
			return e.Answer
		}
	}
	t.Fatal("no answer")
	return nil
}

func deployPatch(name string, replicas string) string {
	return "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: " + name + "\n  namespace: default\nspec:\n  replicas: " + replicas + "\n"
}

func TestFix_ApplyUsesGuards(t *testing.T) {
	ctx := context.Background()
	f, model := explainFixture(t)
	setPolicy(t, f, "prod", config.AIPolicyAny)
	setPolicy(t, f, "ro", config.AIPolicyAny)

	// Production: the confirmation and audit of a manual edit.
	prod := deployRef
	prod.Cluster = "prod"
	answer := fixFor(t, f, model, prod, deployPatch("web", "0"))
	require.True(t, answer.PatchApplies)
	f.audit.reset()
	f.confirms.deny = true
	_, err := f.core.Apply(ctx, prod, answer.Patch, "5")
	require.Error(t, err)
	msgs := f.confirms.messages()
	assert.Contains(t, msgs[len(msgs)-1], "Scale Deployment")
	f.confirms.deny = false
	_, err = f.core.Apply(ctx, prod, answer.Patch, "5")
	require.NoError(t, err)
	entries := f.audit.all()
	require.Len(t, entries, 2)
	assert.Equal(t, "apply", entries[1].Verb)

	// Read-only: core refuses.
	ro := deployRef
	ro.Cluster = "ro"
	answer = fixFor(t, f, model, ro, deployPatch("web", "3"))
	require.True(t, answer.PatchApplies)
	_, err = f.core.Apply(ctx, ro, answer.Patch, "5")
	require.Error(t, err)
	assert.Equal(t, apierr.Forbidden, codeOf(t, err))

	// A stale version is a conflict, which the UI shows as it does for edits.
	answer = fixFor(t, f, model, deployRef, deployPatch("web", "3"))
	f.clusters["dev"].dyn.PrependReactor("update", "deployments", func(a k8stesting.Action) (bool, runtime.Object, error) {
		got := a.(k8stesting.UpdateAction).GetObject().(*unstructured.Unstructured).GetResourceVersion()
		assert.Equal(t, "4", got)
		return true, nil, apierrors.NewConflict(k8sschema.GroupResource{Resource: "deployments"}, "web", assert.AnError)
	})
	_, err = f.core.Apply(ctx, deployRef, answer.Patch, "4")
	require.Error(t, err)
	assert.Equal(t, apierr.Conflict, codeOf(t, err))
}

func TestFix_RejectsWrongObject(t *testing.T) {
	f, model := explainFixture(t)
	good := deployPatch("web", "3")
	assert.True(t, fixFor(t, f, model, deployRef, good).PatchApplies)
	for name, patch := range map[string]string{
		"kind":         strings.Replace(good, "kind: Deployment", "kind: StatefulSet", 1),
		"apiVersion":   strings.Replace(good, "apps/v1", "apps/v1beta1", 1),
		"name":         deployPatch("other", "3"),
		"namespace":    strings.Replace(good, "namespace: default", "namespace: kube-system", 1),
		"no namespace": strings.Replace(good, "  namespace: default\n", "", 1),
		"two objects":  good + "---\n" + deployPatch("other", "3"),
		"redacted":     good + "  token: '[REDACTED]'\n",
		"truncated":    good + "  # [truncated]\n",
		"escaped":      good + "  note: a &lt; b\n",
		"not YAML":     "{",
		"not a map":    "- a",
	} {
		answer := fixFor(t, f, model, deployRef, patch)
		assert.Equal(t, patch, answer.Patch, "%s: still shown", name)
		assert.False(t, answer.PatchApplies, name)
	}
}

func widget(name, ns, rv string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "example.com/v1", "kind": "Widget",
		"metadata": map[string]any{"name": name, "namespace": ns, "resourceVersion": rv},
		"spec":     map[string]any{"colour": "red"},
	}}
}

// A Secret's annotations can repeat its values in a form no pattern knows.
func TestExplain_SecretAnnotationNeverSent(t *testing.T) {
	f, model := explainFixture(t)
	const opaque = "zq81-kfj-lmv"
	for _, path := range []string{"", "metadata.annotations", "data.pin"} {
		runAIToEnd(t, f, explain(aiSecretRef, path))
	}
	require.Len(t, model.requests(), 3)
	for _, req := range model.requests() {
		body := ai.RequestBody(req)
		assert.Contains(t, body, "field: ")
		assert.Contains(t, body, "example.com/copy")
		assert.NotContains(t, body, opaque)
		assert.NotContains(t, body, "enE4MS1rZmotbG12")
	}
}

func TestFix_RejectsSecretPatch(t *testing.T) {
	f, model := explainFixture(t)
	answer := fixFor(t, f, model, aiSecretRef, "apiVersion: v1\nkind: Secret\nmetadata:\n  name: s1\n  namespace: default\ntype: Opaque\n")
	assert.False(t, answer.PatchApplies)
}

// The diff is read with YAML 1.2 and Apply with sigs.k8s.io/yaml: the patch is
// given as Apply reads it.
func TestFix_PatchShowsWhatApplyWrites(t *testing.T) {
	f, model := explainFixture(t)
	head := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n  namespace: default\nspec:\n"
	for name, c := range map[string]struct{ body, want string }{
		"U+2028":            {"  replicas: 2 # ok\u2028  hidden: true\n", "  hidden: true\n"},
		"U+0085":            {"  replicas: 2 # ok\u0085  hidden: true\n", "  hidden: true\n"},
		"lone CR":           {"  replicas: 2 # ok\r  hidden: true\n", "  hidden: true\n"},
		"octal":             {"  mode: 0644\n", "  mode: 420\n"},
		"volatile metadata": {"  replicas: 2\n", "  replicas: 2\n"},
	} {
		answer := fixFor(t, f, model, deployRef, head+c.body)
		require.True(t, answer.PatchApplies, name)
		assert.Contains(t, answer.Patch, c.want, name)
		assert.NotContains(t, answer.Patch, "#", name)
		assert.Equal(t, "5", answer.ResourceVersion, name)
	}
	answer := fixFor(t, f, model, deployRef, strings.Replace(head, "default\n", "default\n  uid: x\n  managedFields: []\n", 1)+"  replicas: 2\n")
	assert.NotContains(t, answer.Patch, "uid")
	assert.NotContains(t, answer.Patch, "managedFields")
	// A value with a character the model never saw as it is cannot be applied.
	assert.False(t, fixFor(t, f, model, deployRef, head+`  note: "a\u2028b"`).PatchApplies)
	assert.False(t, fixFor(t, f, model, deployRef, head+`  note: "\u005BREDACTED]"`).PatchApplies)
}

func setObject(t *testing.T, f *fixture, ref stream.ObjectRef, change func(*unstructured.Unstructured)) {
	t.Helper()
	r := resourceFor(f.clusters[ref.Cluster].dyn, ref)
	u, err := r.Get(context.Background(), ref.Name, metav1.GetOptions{})
	require.NoError(t, err)
	change(u)
	_, err = r.Update(context.Background(), u, metav1.UpdateOptions{})
	require.NoError(t, err)
}

func TestFix_KeepsStatusAndLastApplied(t *testing.T) {
	ctx := context.Background()
	f, model := explainFixture(t)
	setObject(t, f, widgetRef, func(u *unstructured.Unstructured) {
		u.SetAnnotations(map[string]string{lastApplied: `{"spec":{"colour":"red"}}`})
		u.Object["status"] = map[string]any{"phase": "Ready"}
	})
	head := "apiVersion: example.com/v1\nkind: Widget\nmetadata:\n  name: w1\n  namespace: default\nspec:\n  colour: blue\n"
	for name, patch := range map[string]string{"missing": head, "set": head + "status:\n  phase: Broken\n"} {
		answer := fixFor(t, f, model, widgetRef, patch)
		require.True(t, answer.PatchApplies, name)
		_, err := f.core.Apply(ctx, widgetRef, answer.Patch, answer.ResourceVersion)
		require.NoError(t, err, name)
		got, err := resourceFor(f.clusters["dev"].dyn, widgetRef).Get(ctx, "w1", metav1.GetOptions{})
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"phase": "Ready"}, got.Object["status"], name)
		assert.Equal(t, `{"spec":{"colour":"red"}}`, got.GetAnnotations()[lastApplied], name)
	}
	// An object without them gets none from the patch.
	answer := fixFor(t, f, model, deployRef, deployPatch("web", "3")+"status:\n  replicas: 9\n")
	assert.NotContains(t, answer.Patch, "status")
}

// The version is the one the model saw, not the one at the time of Apply.
func TestFix_VersionIsTheEvidences(t *testing.T) {
	f, model := explainFixture(t)
	model.during = func() {
		setObject(t, f, deployRef, func(u *unstructured.Unstructured) { u.SetResourceVersion("6") })
	}
	assert.Equal(t, "5", fixFor(t, f, model, deployRef, deployPatch("web", "3")).ResourceVersion)
}

func TestFix_ObjectCutFromTheContext(t *testing.T) {
	f, model := explainFixture(t)
	model.window = 1500
	setObject(t, f, deployRef, func(u *unstructured.Unstructured) {
		labels := map[string]string{}
		for i := range 400 {
			labels["label-"+strconv.Itoa(i)] = "v"
		}
		u.SetLabels(labels)
	})
	assert.False(t, fixFor(t, f, model, deployRef, deployPatch("web", "3")).PatchApplies)
}

// Redaction drops or changes these characters without a mark.
func TestFix_ObjectRedactionAlters(t *testing.T) {
	for name, value := range map[string]string{"CRLF": "a\r\nb", "format": "a\u200db", "space": "a\u00a0b"} {
		f, model := explainFixture(t)
		setObject(t, f, deployRef, func(u *unstructured.Unstructured) { u.SetAnnotations(map[string]string{"n": value}) })
		assert.False(t, fixFor(t, f, model, deployRef, deployPatch("web", "3")).PatchApplies, name)
	}
}

// An Explain thread takes follow-ups, as a Diagnose thread does.
func TestExplain_FollowUp(t *testing.T) {
	f, model := explainFixture(t)
	thread := runAIToEnd(t, f, explain(deployRef, "spec"))[0].ThreadID
	events := runAIToEnd(t, f, AIRequest{Feature: "explain", ThreadID: thread, Text: "and replicas?"})
	assert.Empty(t, aiErrors(events))
	require.Len(t, model.requests(), 2)
	sent := model.requests()[1].Messages
	assert.Equal(t, ai.Message{Role: ai.RoleUser, Text: "and replicas?"}, sent[len(sent)-1])
}

// Only Diagnose suggests fixes.
func TestExplain_NoAnswerNoPatch(t *testing.T) {
	f, model := explainFixture(t)
	block, err := json.Marshal(map[string]any{"likelyCause": "c", "patch": deployPatch("web", "0")})
	require.NoError(t, err)
	model.events = textReply("E.g.\n```json\n" + string(block) + "\n```")
	for _, e := range runAIToEnd(t, f, explain(deployRef, "spec")) {
		assert.NotEqual(t, aiAnswer, e.Kind)
	}
}

// What Apply would read differently from the patch is not offered to Apply.
func TestFix_RejectsWhatDoesNotRoundTrip(t *testing.T) {
	f, model := explainFixture(t)
	good := deployPatch("web", "3")
	meta := func(extra string) string {
		return strings.Replace(good, "  namespace: default\n", "  namespace: default\n"+extra, 1)
	}
	for name, patch := range map[string]string{
		// GetAnnotations drops every annotation when one is not a string.
		"annotation":  meta("  annotations:\n    keep: v\n    a: true\n"),
		"label":       meta("  labels:\n    x: 1\n"),
		"merge key":   good + "  template:\n    \"<<\": {a: b}\n",
		"merge value": good + "  note:\n    \"<<\": text\n",
	} {
		assert.False(t, fixFor(t, f, model, deployRef, patch).PatchApplies, name)
	}
	answer := fixFor(t, f, model, deployRef, meta("  annotations:\n    a: \"true\"\n  labels:\n    x: \"1\"\n"))
	assert.True(t, answer.PatchApplies)
}

// A full replacement made from a redacted copy would drop or change what the
// model never saw.
func TestFix_ObjectWithHiddenValues(t *testing.T) {
	const why = "Spar hid values in this object, so it can't apply a full replacement safely"
	env := func(u *unstructured.Unstructured) {
		u.Object["spec"] = map[string]any{"replicas": int64(2), "env": []any{map[string]any{"name": "DB_PASSWORD", "value": "hunter2"}}}
	}
	label := func(u *unstructured.Unstructured) { u.SetLabels(map[string]string{"team": "acme-internal"}) }
	key := func(u *unstructured.Unstructured) {
		u.SetAnnotations(map[string]string{strings.Repeat("k", 5000): "v"})
	}
	for name, c := range map[string]struct {
		change   func(*unstructured.Unstructured)
		patterns []string
		why      string
	}{
		"env":          {env, nil, why},
		"user pattern": {label, []string{"acme-[a-z]+"}, why},
		"long key":     {key, nil, ""},
	} {
		f, model := explainFixture(t)
		s, err := f.core.GetSettings(context.Background())
		require.NoError(t, err)
		s.AI.Redact = c.patterns
		require.NoError(t, f.core.SaveSettings(context.Background(), s))
		setObject(t, f, deployRef, c.change)
		answer := fixFor(t, f, model, deployRef, deployPatch("web", "3"))
		assert.False(t, answer.PatchApplies, name)
		assert.Equal(t, c.why, answer.PatchBlocked, name)
	}
}

// Patterns added between two messages hide from the model what it saw before.
func TestFix_FollowUpUnderNewPatterns(t *testing.T) {
	f, model := explainFixture(t)
	block, err := json.Marshal(map[string]any{"likelyCause": "c", "patch": deployPatch("web", "3")})
	require.NoError(t, err)
	model.events = textReply("```json\n" + string(block) + "\n```")
	first := runAIToEnd(t, f, diagnose(deployRef))
	s, err := f.core.GetSettings(context.Background())
	require.NoError(t, err)
	s.AI.Redact = []string{"replicas"}
	require.NoError(t, f.core.SaveSettings(context.Background(), s))
	events := runAIToEnd(t, f, AIRequest{Feature: "diagnose", ThreadID: first[0].ThreadID, Text: "again"})
	for _, e := range events {
		if e.Kind == aiAnswer {
			assert.False(t, e.Answer.PatchApplies)
			return
		}
	}
	t.Fatal("no answer")
}
