package resources

import (
	"slices"
	"testing"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestCRDColumnsFollowListedVersion(t *testing.T) {
	crd := parse(t, `
spec:
  versions:
  - name: v1alpha1
    served: true
    storage: true
    additionalPrinterColumns: [{name: Old, type: string, jsonPath: .spec.old}]
  - name: v1
    served: true
    storage: false
    additionalPrinterColumns: [{name: New, type: string, jsonPath: .spec.new}]
`)
	for version, want := range map[string][]ColumnHeader{
		"v1":       {{Name: "New", Type: "string"}},
		"v1alpha1": {{Name: "Old", Type: "string"}},
		"v2":       nil,
	} {
		gk := schema.GroupKind{Group: "example.com", Kind: "Widget"}
		if got := headers(ColumnsFor(gk, version, crd)); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", version, got, want)
		}
	}
}
