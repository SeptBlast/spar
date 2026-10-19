package cache

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	toolscache "k8s.io/client-go/tools/cache"
)

// lastAppliedAnnotation is written by `kubectl apply` and duplicates the
// whole object; it is dropped from cached objects to save memory.
const lastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"

// StripTransform is an informer TransformFunc that removes
// metadata.managedFields and the kubectl last-applied annotation from
// *unstructured.Unstructured and *metav1.PartialObjectMetadata objects
// (including those wrapped in DeletedFinalStateUnknown). Other types are
// returned unchanged.
func StripTransform(obj any) (any, error) {
	switch o := obj.(type) {
	case *unstructured.Unstructured:
		stripUnstructured(o)
	case *metav1.PartialObjectMetadata:
		stripMeta(&o.ObjectMeta)
	case toolscache.DeletedFinalStateUnknown:
		inner, err := StripTransform(o.Obj)
		if err != nil {
			return nil, err
		}
		o.Obj = inner
		return o, nil
	}
	return obj, nil
}

func stripUnstructured(u *unstructured.Unstructured) {
	md, ok := u.Object["metadata"].(map[string]any)
	if !ok {
		return
	}
	delete(md, "managedFields")
	ann, ok := md["annotations"].(map[string]any)
	if !ok {
		return
	}
	delete(ann, lastAppliedAnnotation)
	if len(ann) == 0 {
		delete(md, "annotations")
	}
}

func stripMeta(m *metav1.ObjectMeta) {
	m.ManagedFields = nil
	if m.Annotations == nil {
		return
	}
	delete(m.Annotations, lastAppliedAnnotation)
	if len(m.Annotations) == 0 {
		m.Annotations = nil
	}
}
