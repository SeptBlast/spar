package core

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"

	yamlv3 "go.yaml.in/yaml/v3"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/yaml"

	"github.com/SeptBlast/spar/internal/ai"
	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/schema"
)

const (
	featureExplain = "explain"
	// maxFieldPath bounds the path an explain names.
	maxFieldPath = 1024
)

// fieldPath reads the Text of an explain request: a field path, "" for the
// whole document.
func fieldPath(text string) ([]schema.Segment, error) {
	if len(text) > maxFieldPath {
		return nil, apierr.New(apierr.Invalid, "the field path is too long")
	}
	path, err := schema.ParsePath(text)
	if err != nil {
		return nil, apierr.New(apierr.Invalid, "that is not a field path")
	}
	return path, nil
}

// buildExplain reads p's object and what the cluster's schema says about the
// field asked about, and fits them to the provider. A schema that cannot be
// had is said to the model, not an error.
func (c *Core) buildExplain(ctx context.Context, p *aiPrepared, provider ai.Provider) error {
	path, err := fieldPath(p.text)
	if err != nil {
		return err
	}
	obj, err := resourceFor(p.conn.Dynamic, p.ref).Get(ctx, p.ref.Name, metav1.GetOptions{})
	if err != nil {
		return c.apiError(p.ref.Cluster, p.conn, err)
	}
	var field schema.Field
	unknown := ""
	m := &schema.Manifest{APIVersion: obj.GetAPIVersion(), Kind: obj.GetKind()}
	doc, err := c.schemaFor(ctx, p.ref.Cluster, p.conn, m)
	switch {
	case errors.Is(err, errNoSchema):
		unknown = "the cluster serves no schema for " + m.APIVersion
	case err != nil:
		e := apierr.As(c.apiError(p.ref.Cluster, p.conn, err))
		if e.Code == apierr.AuthExpired || ctx.Err() != nil {
			return e
		}
		unknown = "the cluster's schema could not be read"
	default:
		f, kind, found := doc.Field(m, path)
		switch {
		case !kind:
			unknown = "the cluster serves no schema for " + m.APIVersion + " " + m.Kind
		case !found:
			unknown = "the schema does not declare this field"
		}
		field = f
	}
	name := p.ref.Name
	if p.ref.Namespace != "" {
		name = p.ref.Namespace + "/" + name
	}
	target := ai.Redact(m.Kind+" "+name, p.redact)
	budget := inputBudget(provider) - ai.EstimateTokens(ai.RequestBody(ai.ExplainRequest(target, nil)))
	blocks, err := ai.ExplainBlocks(ctx, p.text, field, unknown, obj, budget, p.redact)
	if err != nil {
		return wrap(err)
	}
	p.req, p.built = ai.ExplainRequest(target, blocks), true
	return nil
}

// fixPatch reports whether patch may be offered to Apply over p's object: one
// YAML document naming exactly that object, which the model was shown whole.
// The model saw a redacted copy, so a patch carrying its marks would write
// them over real values; a Secret's values it never saw at all.
//
// It returns the patch as Apply will read it, which is what is to be shown:
// other YAML readers see other documents (line breaks, octals). The status and
// the last-applied annotation are the object's, since a fix changes neither
// and the model saw no annotation to keep.
func fixPatch(ts *typeSet, p *aiPrepared, patch string) (string, bool) {
	if patch == "" || isSecret(p.ref) || p.live == nil || !p.whole || marked(patch) {
		return "", false
	}
	rt, ok := ts.byGVR[p.ref.GVR]
	if !ok {
		return "", false
	}
	// Apply takes the first document only.
	dec := yamlv3.NewDecoder(strings.NewReader(patch))
	var doc yamlv3.Node
	if dec.Decode(&doc) != nil || !errors.Is(dec.Decode(&doc), io.EOF) {
		return "", false
	}
	m := map[string]any{}
	if yaml.Unmarshal([]byte(patch), &m) != nil {
		return "", false
	}
	u := &unstructured.Unstructured{Object: m}
	// kubectl would put a patch without a namespace into its current one.
	if u.GetNamespace() != p.ref.Namespace || matchRef(u, p.ref, rt.Kind, rt.Namespaced) != nil {
		return "", false
	}
	// One that is not a string would drop them all when they are rewritten.
	for _, f := range []string{"annotations", "labels"} {
		if _, _, err := unstructured.NestedStringMap(u.Object, "metadata", f); err != nil {
			return "", false
		}
	}
	// What the diff leaves out is not the model's to set.
	delete(u.Object, "status")
	for _, f := range []string{"managedFields", "resourceVersion", "uid", "creationTimestamp", "generation", "selfLink"} {
		unstructured.RemoveNestedField(u.Object, "metadata", f)
	}
	unstructured.RemoveNestedField(u.Object, "metadata", "annotations", lastAppliedAnnotation)
	// Where the object holds characters that redaction alters, the model's
	// copy of it was not the object.
	live := p.live.DeepCopy()
	delete(live.Object, "status")
	unstructured.RemoveNestedField(live.Object, "metadata", "managedFields")
	unstructured.RemoveNestedField(live.Object, "metadata", "annotations", lastAppliedAnnotation)
	if anyString(live.Object, ai.Altered) || anyString(u.Object, func(s string) bool { return ai.Altered(s) || marked(s) }) {
		return "", false
	}
	if status, ok := p.live.Object["status"]; ok {
		u.Object["status"] = runtime.DeepCopyJSONValue(status)
	}
	annotations := u.GetAnnotations()
	if v, ok := p.live.GetAnnotations()[lastAppliedAnnotation]; ok {
		if annotations == nil {
			annotations = map[string]string{}
		}
		annotations[lastAppliedAnnotation] = v
		u.SetAnnotations(annotations)
	} else if len(annotations) == 0 {
		unstructured.RemoveNestedField(u.Object, "metadata", "annotations")
	}
	out, err := yaml.Marshal(u.Object)
	// A key such as "<<" is written plain and read back as something else.
	if err != nil || !readsAs(out) {
		return "", false
	}
	return string(out), true
}

// readsAs reports whether the object Apply reads from out is written as out.
func readsAs(out []byte) bool {
	m := map[string]any{}
	if yaml.Unmarshal(out, &m) != nil {
		return false
	}
	again, err := yaml.Marshal(m)
	return err == nil && bytes.Equal(again, out)
}

// marked reports whether s carries what stands for something not sent.
func marked(s string) bool {
	return strings.Contains(s, "[REDACTED]") || strings.Contains(s, "[truncated]") || strings.Contains(s, "&lt;")
}

// anyString reports whether bad holds for a key or string value of v.
func anyString(v any, bad func(string) bool) bool {
	switch v := v.(type) {
	case string:
		return bad(v)
	case map[string]any:
		for k, child := range v {
			if bad(k) || anyString(child, bad) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(v, func(child any) bool { return anyString(child, bad) })
	}
	return false
}
