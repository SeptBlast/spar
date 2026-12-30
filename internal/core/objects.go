package core

import (
	"context"
	"encoding/base64"
	"fmt"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/security"
	"github.com/SeptBlast/spar/internal/stream"
)

const (
	maskedValue = "***"
	maxEvents   = 100

	confirmedApplyTimeout = 30 * time.Second

	lastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"

	// maxKeyLen is the longest ConfigMap or Secret key Kubernetes accepts.
	maxKeyLen = 253

	invalidBase64Message = "value is not valid base64"
	// Secret values are never shown on production clusters, and a Secret
	// cannot be edited without seeing it.
	secretHiddenMessage   = "secret values are hidden on production clusters"
	secretReadOnlyMessage = "secrets cannot be edited on production clusters"
)

func resourceFor(d dynamic.Interface, ref stream.ObjectRef) dynamic.ResourceInterface {
	r := d.Resource(ref.GVR.ToSchema())
	if ref.Namespace != "" {
		return r.Namespace(ref.Namespace)
	}
	return r
}

func isSecret(ref stream.ObjectRef) bool {
	return ref.GVR.Group == "" && ref.GVR.Resource == "secrets"
}

// render strips managedFields, masks Secret values unless reveal is set and
// encodes u as YAML.
func render(ref stream.ObjectRef, u *unstructured.Unstructured, reveal bool) (*Object, error) {
	u = u.DeepCopy()
	unstructured.RemoveNestedField(u.Object, "metadata", "managedFields")
	if isSecret(ref) && !reveal {
		for _, field := range []string{"data", "stringData"} {
			m, ok := u.Object[field].(map[string]any)
			if !ok {
				continue
			}
			for k := range m {
				m[k] = maskedValue
			}
		}
		// kubectl apply stores the full manifest, secret values included.
		ann := u.GetAnnotations()
		if _, ok := ann[lastAppliedAnnotation]; ok {
			delete(ann, lastAppliedAnnotation)
			if len(ann) == 0 {
				ann = nil
			}
			u.SetAnnotations(ann)
		}
	}
	resources.MaskExposedSecrets(ref.GVR, u.Object)
	b, err := yaml.Marshal(u.Object)
	if err != nil {
		return nil, apierr.New(apierr.Internal, "encode object: %v", err)
	}
	return &Object{Ref: ref, YAML: string(b), ResourceVersion: u.GetResourceVersion(), Kind: u.GetKind()}, nil
}

// Get fetches one object live from the API server. Revealing a Secret is
// refused on production clusters and audited either way.
func (c *Core) Get(ctx context.Context, ref stream.ObjectRef, opts GetOptions) (obj *Object, err error) {
	if err := validRef(ref); err != nil {
		return nil, err
	}
	if opts.RevealSecret && isSecret(ref) {
		defer func() { c.record("reveal-secret", ref, err) }()
		if c.tags(ref.Cluster).Production {
			return nil, apierr.New(apierr.Forbidden, secretHiddenMessage)
		}
	}
	conn, err := c.conn(ctx, ref.Cluster)
	if err != nil {
		return nil, err
	}
	u, err := resourceFor(conn.Dynamic, ref).Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		return nil, c.apiError(ref.Cluster, conn, err)
	}
	// The cluster may have been tagged production while the value was fetched.
	if opts.RevealSecret && isSecret(ref) && c.tags(ref.Cluster).Production {
		return nil, apierr.New(apierr.Forbidden, secretHiddenMessage)
	}
	return render(ref, u, opts.RevealSecret)
}

// Events lists the core/v1 Events about an object, newest first, at most 100.
func (c *Core) Events(ctx context.Context, ref stream.ObjectRef) ([]EventItem, error) {
	if err := validRef(ref); err != nil {
		return nil, err
	}
	conn, err := c.conn(ctx, ref.Cluster)
	if err != nil {
		return nil, err
	}
	// Metadata only: the UID is all that is needed, and Secret values must
	// never be loaded for it.
	var meta metav1.Object
	r := conn.Metadata.Resource(ref.GVR.ToSchema())
	if ref.Namespace != "" {
		meta, err = r.Namespace(ref.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
	} else {
		meta, err = r.Get(ctx, ref.Name, metav1.GetOptions{})
	}
	if err != nil {
		return nil, c.apiError(ref.Cluster, conn, err)
	}
	sel := fields.OneTermEqualSelector("involvedObject.uid", string(meta.GetUID())).String()
	list, err := conn.Kube.CoreV1().Events(ref.Namespace).List(ctx, metav1.ListOptions{FieldSelector: sel})
	if err != nil {
		return nil, c.apiError(ref.Cluster, conn, err)
	}
	items := make([]EventItem, 0, len(list.Items))
	for i := range list.Items {
		items = append(items, eventItem(&list.Items[i]))
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].LastSeen.After(items[j].LastSeen) })
	if len(items) > maxEvents {
		items = items[:maxEvents]
	}
	return items, nil
}

func eventItem(e *corev1.Event) EventItem {
	it := EventItem{Type: e.Type, Reason: e.Reason, Message: e.Message, Count: e.Count}
	it.Source = e.Source.Component
	if it.Source == "" {
		it.Source = e.ReportingController
	}
	latest := func(t time.Time) {
		if t.After(it.LastSeen) {
			it.LastSeen = t
		}
	}
	latest(e.LastTimestamp.Time)
	latest(e.EventTime.Time)
	if e.Series != nil {
		latest(e.Series.LastObservedTime.Time)
		if it.Count == 0 {
			it.Count = e.Series.Count
		}
	}
	if it.LastSeen.IsZero() {
		latest(e.FirstTimestamp.Time)
		latest(e.CreationTimestamp.Time)
	}
	return it
}

// Apply replaces the object at ref with the edited YAML, guarded by
// resourceVersion. Read-only clusters are refused, as are Secrets on
// production clusters, and scaling to zero on a production cluster needs the
// user's confirmation. Every call is audited.
func (c *Core) Apply(ctx context.Context, ref stream.ObjectRef, yamlText string, resourceVersion string) (obj *Object, err error) {
	defer func() { c.record("apply", ref, err) }()
	if err := validRef(ref); err != nil {
		return nil, err
	}
	if c.tags(ref.Cluster).ReadOnly {
		return nil, apierr.New(apierr.Forbidden, "cluster is read-only")
	}
	if isSecret(ref) && c.tags(ref.Cluster).Production {
		return nil, apierr.New(apierr.Forbidden, secretReadOnlyMessage)
	}
	if resourceVersion == "" {
		return nil, apierr.New(apierr.Invalid, "resourceVersion is required")
	}
	m := map[string]any{}
	if err := yaml.Unmarshal([]byte(yamlText), &m); err != nil {
		return nil, apierr.New(apierr.Invalid, "malformed YAML: %s", firstLine(err.Error()))
	}
	u := &unstructured.Unstructured{Object: m}
	ts, err := c.typesFor(ctx, ref.Cluster)
	if err != nil {
		return nil, err
	}
	rt, ok := ts.byGVR[ref.GVR]
	if !ok {
		return nil, apierr.New(apierr.NotFound, "resource type %s not found on cluster %q", gvrString(ref.GVR), ref.Cluster)
	}
	if err := matchRef(u, ref, rt.Kind, rt.Namespaced); err != nil {
		return nil, err
	}
	if isSecret(ref) && hasMaskedValue(u) {
		return nil, apierr.New(apierr.Invalid, "secret values are masked; reveal the secret before editing")
	}
	if resources.HasMaskedExposedSecret(ref.GVR, u.Object) {
		return nil, apierr.New(apierr.Invalid, "the matched text of exposed secrets is masked; edit this report with kubectl")
	}
	if p := unfilledPlaceholder(u.Object); p != "" && security.MayHoldPlaceholder(ref.GVR) {
		return nil, apierr.New(apierr.Invalid, "replace %s with a real value before saving", p)
	}
	u.SetResourceVersion(resourceVersion)

	conn, err := c.conn(ctx, ref.Cluster)
	if err != nil {
		return nil, err
	}
	if n, ok := replicasOf(u); ok && n == 0 && c.tags(ref.Cluster).Production {
		cur, err := resourceFor(conn.Dynamic, ref).Get(ctx, ref.Name, metav1.GetOptions{})
		if err != nil {
			return nil, c.apiError(ref.Cluster, conn, err)
		}
		if was, ok := replicasOf(cur); ok && was > 0 {
			if err := c.confirm("Scale to zero in production?", fmt.Sprintf("Scale %s %q in namespace %q on production cluster %q from %v replicas to 0?",
				u.GetKind(), ref.Name, ref.Namespace, ref.Cluster, was)); err != nil {
				return nil, err
			}
			// The dialog may have outlasted the call's deadline, and the
			// cluster may have changed while it was open.
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(c.ctx, confirmedApplyTimeout)
			defer cancel()
			if c.tags(ref.Cluster).ReadOnly {
				return nil, apierr.New(apierr.Forbidden, "cluster is read-only")
			}
			now, err := c.conn(ctx, ref.Cluster)
			if err != nil {
				return nil, err
			}
			if now != conn {
				return nil, apierr.New(apierr.Conflict, "cluster %q reconnected while confirming; apply again", ref.Cluster)
			}
		}
	}
	out, err := resourceFor(conn.Dynamic, ref).Update(ctx, u, metav1.UpdateOptions{})
	if err != nil {
		return nil, c.apiError(ref.Cluster, conn, err)
	}
	return render(ref, out, false)
}

// SetDataKey replaces the value of one existing key in the data of a
// ConfigMap (text) or Secret (base64), if the object is still at
// resourceVersion; otherwise it is a conflict and nothing is written.
// Read-only clusters are refused, as are Secrets on production clusters.
// Every call is audited with the key, never the value. A server error on a
// Secret is replaced by a fixed one: its text may repeat the value.
func (c *Core) SetDataKey(ctx context.Context, ref stream.ObjectRef, key, value, resourceVersion string) (obj *Object, err error) {
	defer func() { c.recordAction("apply", ref, "key="+clip(key, maxKeyLen), err) }()
	if err := requireResource(ref, "", "configmaps", "secrets"); err != nil {
		return nil, err
	}
	secret := isSecret(ref)
	if c.tags(ref.Cluster).ReadOnly {
		return nil, apierr.New(apierr.Forbidden, readOnlyMessage)
	}
	if secret && c.tags(ref.Cluster).Production {
		return nil, apierr.New(apierr.Forbidden, secretReadOnlyMessage)
	}
	if resourceVersion == "" {
		return nil, apierr.New(apierr.Invalid, "resourceVersion is required")
	}
	if secret {
		// The decoder's error quotes its input: don't pass it on.
		if _, err := base64.StdEncoding.DecodeString(value); err != nil {
			return nil, apierr.New(apierr.Invalid, invalidBase64Message)
		}
	}
	conn, err := c.conn(ctx, ref.Cluster)
	if err != nil {
		return nil, err
	}
	r := resourceFor(conn.Dynamic, ref)
	u, err := r.Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		return nil, c.apiError(ref.Cluster, conn, err)
	}
	if u.GetResourceVersion() != resourceVersion {
		return nil, apierr.New(apierr.Conflict, "the object changed on the server since it was loaded")
	}
	data, _ := u.Object["data"].(map[string]any)
	if _, ok := data[key]; !ok {
		return nil, apierr.New(apierr.NotFound, "key %q not found", clip(key, maxKeyLen))
	}
	data[key] = value
	// The server refuses the update if the object moved since the Get.
	out, err := r.Update(ctx, u, metav1.UpdateOptions{})
	if err != nil {
		ae := c.apiError(ref.Cluster, conn, err)
		if secret {
			ae = secretWriteError(ae.Code)
		}
		return nil, ae
	}
	return render(ref, out, false)
}

// secretWriteError is the error shown for a failed write of a Secret key. An
// admission webhook may repeat what it refused, in any quoting.
func secretWriteError(code apierr.Code) *apierr.Error {
	msg := "the API server could not save the change"
	switch code {
	case apierr.Conflict:
		msg = "the object changed on the server since it was loaded"
	case apierr.NotFound:
		msg = "the Secret no longer exists"
	case apierr.Forbidden:
		msg = "the API server forbade the change; check your permissions and admission policies"
	case apierr.Invalid:
		msg = "the API server rejected the change as invalid, for example an immutable or too large Secret"
	case apierr.Unreachable:
		msg = "the cluster is not reachable"
	case apierr.AuthExpired:
		msg = "credentials expired or rejected"
	}
	return apierr.New(code, "%s", msg)
}

// replicasOf reads spec.replicas, which is a float64 after YAML decoding and
// an int64 from the API server.
func replicasOf(u *unstructured.Unstructured) (float64, bool) {
	v, _, _ := unstructured.NestedFieldNoCopy(u.Object, "spec", "replicas")
	switch n := v.(type) {
	case int64:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}

// unfilledPlaceholder finds a placeholder of a suggested fix that was left
// in a value of v, or "". The last-applied annotation is history, not the
// object.
func unfilledPlaceholder(v any) string {
	switch v := v.(type) {
	case string:
		for _, p := range security.Placeholders {
			if strings.Contains(v, p) {
				return p
			}
		}
	case map[string]any:
		for key, child := range v {
			if key == lastAppliedAnnotation {
				continue
			}
			if p := unfilledPlaceholder(child); p != "" {
				return p
			}
		}
	case []any:
		for _, child := range v {
			if p := unfilledPlaceholder(child); p != "" {
				return p
			}
		}
	}
	return ""
}

// hasMaskedValue reports whether a Secret's data or stringData still holds
// the display mask, i.e. was edited without revealing the secret.
func hasMaskedValue(u *unstructured.Unstructured) bool {
	for _, field := range []string{"data", "stringData"} {
		m, _ := u.Object[field].(map[string]any)
		for _, v := range m {
			if v == maskedValue {
				return true
			}
		}
	}
	return false
}

// matchRef rejects YAML naming a different object than ref. An empty
// namespace on a namespaced object is filled in from ref.
func matchRef(u *unstructured.Unstructured, ref stream.ObjectRef, kind string, namespaced bool) error {
	gv, err := schema.ParseGroupVersion(u.GetAPIVersion())
	if err != nil {
		return apierr.New(apierr.Invalid, "invalid apiVersion %q", u.GetAPIVersion())
	}
	if gv.Group != ref.GVR.Group || gv.Version != ref.GVR.Version {
		return apierr.New(apierr.Invalid, "apiVersion %q does not match %s", u.GetAPIVersion(), gvrString(ref.GVR))
	}
	if u.GetKind() != kind {
		return apierr.New(apierr.Invalid, "kind %q does not match %q", u.GetKind(), kind)
	}
	if u.GetName() != ref.Name {
		return apierr.New(apierr.Invalid, "name %q does not match %q", u.GetName(), ref.Name)
	}
	ns := u.GetNamespace()
	if namespaced && ns == "" {
		u.SetNamespace(ref.Namespace)
		ns = ref.Namespace
	}
	if ns != ref.Namespace {
		return apierr.New(apierr.Invalid, "namespace %q does not match %q", ns, ref.Namespace)
	}
	return nil
}

// Delete removes the object at ref. Read-only clusters are refused and
// Production clusters require Confirm to equal the object name. Every call
// is audited.
func (c *Core) Delete(ctx context.Context, ref stream.ObjectRef, opts DeleteOptions) (err error) {
	defer func() { c.record("delete", ref, err) }()
	if err := validRef(ref); err != nil {
		return err
	}
	tags := c.tags(ref.Cluster)
	if tags.ReadOnly {
		return apierr.New(apierr.Forbidden, "cluster is read-only")
	}
	if tags.Production && opts.Confirm != ref.Name {
		return apierr.New(apierr.Invalid, "type the object name to confirm")
	}
	conn, err := c.conn(ctx, ref.Cluster)
	if err != nil {
		return err
	}
	if err := resourceFor(conn.Dynamic, ref).Delete(ctx, ref.Name, metav1.DeleteOptions{}); err != nil {
		return c.apiError(ref.Cluster, conn, err)
	}
	return nil
}
