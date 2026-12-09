package core

import (
	"context"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/stream"
)

const (
	maskedValue = "***"
	maxEvents   = 100

	lastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"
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
	b, err := yaml.Marshal(u.Object)
	if err != nil {
		return nil, apierr.New(apierr.Internal, "encode object: %v", err)
	}
	return &Object{Ref: ref, YAML: string(b), ResourceVersion: u.GetResourceVersion(), Kind: u.GetKind()}, nil
}

// Get fetches one object live from the API server.
func (c *Core) Get(ctx context.Context, ref stream.ObjectRef, opts GetOptions) (*Object, error) {
	if opts.RevealSecret && isSecret(ref) {
		// Secret values are never shown on production clusters; every
		// reveal elsewhere is audited.
		if c.tags(ref.Cluster).Production {
			err := apierr.New(apierr.Forbidden, "secret values are hidden on production clusters")
			c.record("reveal-secret", ref, err)
			return nil, err
		}
		defer c.record("reveal-secret", ref, nil)
	}
	conn, err := c.conn(ctx, ref.Cluster)
	if err != nil {
		return nil, err
	}
	u, err := resourceFor(conn.Dynamic, ref).Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		return nil, apierr.FromK8s(err)
	}
	return render(ref, u, opts.RevealSecret)
}

// Events lists the core/v1 Events about an object, newest first, at most 100.
func (c *Core) Events(ctx context.Context, ref stream.ObjectRef) ([]EventItem, error) {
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
		return nil, apierr.FromK8s(err)
	}
	sel := fields.OneTermEqualSelector("involvedObject.uid", string(meta.GetUID())).String()
	list, err := conn.Kube.CoreV1().Events(ref.Namespace).List(ctx, metav1.ListOptions{FieldSelector: sel})
	if err != nil {
		return nil, apierr.FromK8s(err)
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
// resourceVersion. Read-only clusters are refused. Every call is audited.
func (c *Core) Apply(ctx context.Context, ref stream.ObjectRef, yamlText string, resourceVersion string) (obj *Object, err error) {
	defer func() { c.record("apply", ref, err) }()
	if c.tags(ref.Cluster).ReadOnly {
		return nil, apierr.New(apierr.Forbidden, "cluster is read-only")
	}
	if resourceVersion == "" {
		return nil, apierr.New(apierr.Invalid, "resourceVersion is required")
	}
	m := map[string]any{}
	if err := yaml.Unmarshal([]byte(yamlText), &m); err != nil {
		return nil, apierr.New(apierr.Invalid, "malformed YAML: %v", err)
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
	u.SetResourceVersion(resourceVersion)

	conn, err := c.conn(ctx, ref.Cluster)
	if err != nil {
		return nil, err
	}
	out, err := resourceFor(conn.Dynamic, ref).Update(ctx, u, metav1.UpdateOptions{})
	if err != nil {
		return nil, apierr.FromK8s(err)
	}
	return render(ref, out, false)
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
		return apierr.FromK8s(err)
	}
	return nil
}
