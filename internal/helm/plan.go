package helm

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"

	"helm.sh/helm/v4/pkg/kube"
	"k8s.io/apimachinery/pkg/api/meta"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"
)

const (
	masked        = "***"
	maskedChanged = "*** (changed)"
)

// object is one document of a rendered manifest.
type object struct {
	apiVersion, kind, namespace, name string
	// key identifies it across revisions; a change of version is a change,
	// not a new object.
	key  string
	body map[string]any
	// text is the document as rendered, comments included.
	text string
}

// parseManifest splits a manifest into its objects, a list into its items:
// Helm applies and deletes those one by one. A document without a namespace
// belongs to the release's.
func parseManifest(manifest, releaseNamespace string) []object {
	var out []object
	seen := map[string]int{}
	add := func(body map[string]any, text string) {
		o := object{body: body, text: text, namespace: releaseNamespace}
		o.apiVersion, _ = body["apiVersion"].(string)
		o.kind, _ = body["kind"].(string)
		if md, ok := body["metadata"].(map[string]any); ok {
			o.name, _ = md["name"].(string)
			if ns, _ := md["namespace"].(string); ns != "" {
				o.namespace = ns
			}
		}
		group, _, found := strings.Cut(o.apiVersion, "/")
		if !found {
			group = ""
		}
		o.key = group + "/" + o.kind + "/" + o.namespace + "/" + o.name
		if n := seen[o.key]; n > 0 {
			seen[o.key]++
			o.key = fmt.Sprintf("%s#%d", o.key, n)
		} else {
			seen[o.key] = 1
		}
		out = append(out, o)
	}
	var flatten func(body map[string]any, text, source string)
	flatten = func(body map[string]any, text, source string) {
		// As the API machinery does: what has items is a list, whatever it is
		// called.
		kind, _ := body["kind"].(string)
		items, ok := body["items"].([]any)
		if !ok {
			add(body, text)
			return
		}
		for _, item := range items {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			// Items of a typed list may leave out their type; it is the
			// list's, as the API machinery reads it. A Secret stays one.
			if m["kind"] == nil && m["apiVersion"] == nil {
				m = with(with(m, "kind", strings.TrimSuffix(kind, "List")), "apiVersion", body["apiVersion"])
			}
			b, err := yaml.Marshal(m)
			if err != nil {
				continue // it was parsed from YAML
			}
			flatten(m, source+strings.TrimSpace(string(b)), source)
		}
	}
	r := utilyaml.NewYAMLReader(bufio.NewReader(strings.NewReader(manifest)))
	for {
		doc, err := r.Read()
		if errors.Is(err, io.EOF) || (err != nil && len(doc) == 0) {
			return out
		}
		text := strings.TrimSpace(strings.TrimPrefix(string(bytes.TrimSpace(doc)), "---"))
		var body map[string]any
		if yaml.Unmarshal(doc, &body) != nil {
			// What cannot be parsed cannot be masked.
			out = append(out, object{key: fmt.Sprintf("unparsed/%d", len(out)), name: "unparsed", text: "# unreadable document omitted"})
			continue
		}
		if len(body) == 0 {
			continue
		}
		flatten(body, text, sourceComment(text))
	}
}

// sourceComment is the "# Source:" line a rendered document starts with.
func sourceComment(text string) string {
	if first, _, _ := strings.Cut(text, "\n"); strings.HasPrefix(first, "# Source:") {
		return first + "\n"
	}
	return ""
}

// render is o's text with Secret values masked. old, when set, is the same
// object in the other revision: values that differ from it are marked.
func (o object) render(old map[string]any) string {
	body, hidden := maskSecrets(o.body, old)
	if !hidden {
		return o.text
	}
	b, err := yaml.Marshal(body)
	if err != nil {
		return "# Secret omitted"
	}
	return sourceComment(o.text) + strings.TrimSpace(string(b))
}

// maskSecrets returns body with a Secret's data and stringData values
// masked, and whether there was anything to mask.
func maskSecrets(body, old map[string]any) (map[string]any, bool) {
	if body["kind"] != "Secret" || body["apiVersion"] != "v1" {
		return body, false
	}
	hidden := false
	for _, field := range []string{"data", "stringData"} {
		values, ok := body[field].(map[string]any)
		if !ok {
			continue
		}
		before, _ := old[field].(map[string]any)
		m := make(map[string]any, len(values))
		for k, v := range values {
			m[k] = masked
			if old != nil && !reflect.DeepEqual(before[k], v) {
				m[k] = maskedChanged
			}
		}
		body, hidden = with(body, field, m), true
	}
	return body, hidden
}

// with is a shallow copy of m with key set to v.
func with(m map[string]any, key string, v any) map[string]any {
	out := make(map[string]any, len(m))
	for k, old := range m {
		out[k] = old
	}
	out[key] = v
	return out
}

func join(docs []string) string {
	if len(docs) == 0 {
		return ""
	}
	return "---\n" + strings.Join(docs, "\n---\n") + "\n"
}

// maskManifest is a manifest with its Secret values masked.
func maskManifest(manifest, namespace string) string {
	var docs []string
	for _, o := range parseManifest(manifest, namespace) {
		docs = append(docs, o.render(nil))
	}
	return join(docs)
}

// manifestDiff is the outcome of comparing two rendered manifests: both
// masked, the objects that differ (removed last) and the risky changes.
type manifestDiff struct {
	current, next string
	changes       []ObjectChange
	risks         []string
}

// keeps reports whether Helm leaves a dropped object in the cluster.
func diffManifests(current, next, namespace string, keeps func(object) bool) manifestDiff {
	olds, news := parseManifest(current, namespace), parseManifest(next, namespace)
	byKey := make(map[string]object, len(olds))
	for _, o := range olds {
		byKey[o.key] = o
	}
	d := manifestDiff{changes: []ObjectChange{}, risks: []string{}}
	change := func(o object, kind, before, after string) {
		d.changes = append(d.changes, ObjectChange{
			ID: o.key, APIVersion: o.apiVersion, Kind: o.kind, Namespace: o.namespace, Name: o.name,
			Change: kind, Current: before, New: after,
		})
	}
	var newDocs []string
	for _, n := range news {
		o, existed := byKey[n.key]
		delete(byKey, n.key)
		text := n.render(o.body)
		newDocs = append(newDocs, text)
		switch {
		case !existed:
			change(n, Added, "", text)
		case !reflect.DeepEqual(o.body, n.body):
			change(n, Changed, o.render(nil), text)
		}
		if replicas, ok := replicasOf(n.body); ok && replicas == 0 {
			if before, ok := replicasOf(o.body); !ok || before != 0 {
				d.risks = append(d.risks, fmt.Sprintf("%s %s/%s is scaled to zero", n.kind, n.namespace, n.name))
			}
		}
	}
	var oldDocs []string
	for _, o := range olds {
		text := o.render(nil)
		oldDocs = append(oldDocs, text)
		if _, gone := byKey[o.key]; !gone {
			continue
		}
		if keeps(o) {
			change(o, Kept, text, "")
			continue
		}
		change(o, Removed, text, "")
		d.risks = append(d.risks, fmt.Sprintf("%s %s/%s is deleted", o.kind, o.namespace, o.name))
	}
	d.current, d.next = join(oldDocs), join(newDocs)
	return d
}

// manifestKeeps reads the resource policy from the manifest: all there is for
// two stored revisions.
func manifestKeeps(o object) bool {
	md, _ := o.body["metadata"].(map[string]any)
	annotations, _ := md["annotations"].(map[string]any)
	return annotations[kube.ResourcePolicyAnno] == kube.KeepPolicy
}

// liveKeeps reads the resource policy from the object in the cluster, as an
// upgrade does before it deletes. What cannot be read counts as deleted.
func liveKeeps(client kube.Interface) func(object) bool {
	return func(o object) bool {
		b, err := yaml.Marshal(o.body)
		if err != nil {
			return false
		}
		found, err := client.Build(bytes.NewReader(b), false)
		if err != nil || len(found) != 1 || found[0].Get() != nil {
			return false
		}
		annotations, err := meta.NewAccessor().Annotations(found[0].Object)
		return err == nil && annotations[kube.ResourcePolicyAnno] == kube.KeepPolicy
	}
}

func replicasOf(body map[string]any) (float64, bool) {
	spec, _ := body["spec"].(map[string]any)
	n, ok := spec["replicas"].(float64)
	return n, ok
}
