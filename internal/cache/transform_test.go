package cache

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	toolscache "k8s.io/client-go/tools/cache"
)

const lastApplied = "kubectl.kubernetes.io/last-applied-configuration"

func TestStripTransformRemovesManagedFieldsAndLastApplied(t *testing.T) {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": map[string]any{
			"name":      "a",
			"namespace": "default",
			"annotations": map[string]any{
				lastApplied: "{}",
				"keep":      "me",
			},
			"managedFields": []any{map[string]any{"manager": "kubectl"}},
		},
	}}
	out, err := StripTransform(u)
	if err != nil {
		t.Fatal(err)
	}
	got := out.(*unstructured.Unstructured)
	if got.GetManagedFields() != nil {
		t.Fatalf("managedFields not stripped: %v", got.GetManagedFields())
	}
	if _, ok := got.GetAnnotations()[lastApplied]; ok {
		t.Fatal("last-applied annotation not stripped")
	}
	if got.GetAnnotations()["keep"] != "me" {
		t.Fatalf("other annotations lost: %v", got.GetAnnotations())
	}
}

func TestStripTransformDropsEmptyAnnotations(t *testing.T) {
	u := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"name":        "a",
			"annotations": map[string]any{lastApplied: "{}"},
		},
	}}
	out, err := StripTransform(u)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, _ := unstructured.NestedFieldNoCopy(out.(*unstructured.Unstructured).Object, "metadata", "annotations"); found {
		t.Fatal("empty annotations map should be removed")
	}
}

func TestStripTransformPartialObjectMetadata(t *testing.T) {
	p := &metav1.PartialObjectMetadata{ObjectMeta: metav1.ObjectMeta{
		Name:          "s",
		Annotations:   map[string]string{lastApplied: "{}"},
		ManagedFields: []metav1.ManagedFieldsEntry{{Manager: "kubectl"}},
	}}
	out, err := StripTransform(p)
	if err != nil {
		t.Fatal(err)
	}
	got := out.(*metav1.PartialObjectMetadata)
	if got.ManagedFields != nil || got.Annotations != nil {
		t.Fatalf("not stripped: %+v", got.ObjectMeta)
	}
}

func TestStripTransformDeletedFinalStateUnknown(t *testing.T) {
	u := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"name":          "a",
			"managedFields": []any{map[string]any{"manager": "kubectl"}},
		},
	}}
	in := toolscache.DeletedFinalStateUnknown{Key: "a", Obj: u}
	out, err := StripTransform(in)
	if err != nil {
		t.Fatal(err)
	}
	d, ok := out.(toolscache.DeletedFinalStateUnknown)
	if !ok || d.Key != "a" {
		t.Fatalf("unexpected %#v", out)
	}
}

func TestStripTransformPassesOtherTypes(t *testing.T) {
	out, err := StripTransform("x")
	if err != nil || out != "x" {
		t.Fatalf("got %v, %v", out, err)
	}
}
