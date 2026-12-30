package resources

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/util/jsonpath"
)

// ColumnDef is one table column: its header and how to render a cell.
type ColumnDef struct {
	Header ColumnHeader
	Value  func(*unstructured.Unstructured) string
}

// ColumnsFor returns the extra columns for a kind listed at version. Name,
// Namespace and Age are fixed row fields and never appear here. Argo CD and
// Flux kinds have their own columns. For other custom resources pass the CRD
// to get that version's printer columns; the result is never nil.
func ColumnsFor(gk schema.GroupKind, version string, crd *unstructured.Unstructured) []ColumnDef {
	if defs, ok := gitopsColumns[gk]; ok {
		return defs
	}
	if crd != nil {
		return crdColumns(crd, version)
	}
	if defs, ok := builtinColumns[gk]; ok {
		return defs
	}
	return []ColumnDef{}
}

// crdColumns builds columns from additionalPrinterColumns of the named
// version, skipping Age and columns with priority > 0.
func crdColumns(crd *unstructured.Unstructured, version string) []ColumnDef {
	defs := []ColumnDef{}
	versions, _, _ := unstructured.NestedSlice(crd.Object, "spec", "versions")
	var cols []any
	for _, raw := range versions {
		if v, _ := raw.(map[string]any); v["name"] == version {
			cols, _, _ = unstructured.NestedSlice(v, "additionalPrinterColumns")
			break
		}
	}
	for _, raw := range cols {
		c, _ := raw.(map[string]any)
		name, _ := c["name"].(string)
		if name == "" || strings.EqualFold(name, "Age") {
			continue
		}
		if p, ok := c["priority"]; ok && toInt(p) > 0 {
			continue
		}
		typ, _ := c["type"].(string)
		path, _ := c["jsonPath"].(string)
		defs = append(defs, ColumnDef{Header: ColumnHeader{Name: name, Type: typ}, Value: jsonPathValue(path)})
	}
	return defs
}

func toInt(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	}
	return 0
}

// jsonPathValue compiles path once. A compile error yields a column that is
// always empty; evaluation errors and missing fields also yield "".
func jsonPathValue(path string) func(*unstructured.Unstructured) string {
	empty := func(*unstructured.Unstructured) string { return "" }
	if path == "" {
		return empty
	}
	jp := jsonpath.New("col").AllowMissingKeys(true)
	if err := jp.Parse("{" + path + "}"); err != nil {
		return empty
	}
	// FindResults mutates jp's internal state, so evaluation is serialised.
	var mu sync.Mutex
	return func(u *unstructured.Unstructured) (out string) {
		mu.Lock()
		defer mu.Unlock()
		defer func() {
			if recover() != nil {
				out = ""
			}
		}()
		results, err := jp.FindResults(u.Object)
		if err != nil {
			return ""
		}
		var parts []string
		for _, rs := range results {
			for _, v := range rs {
				parts = append(parts, formatValue(v))
			}
		}
		return strings.Join(parts, ",")
	}
}

func formatValue(v reflect.Value) string {
	if !v.IsValid() || !v.CanInterface() {
		return ""
	}
	i := v.Interface()
	switch x := i.(type) {
	case nil:
		return ""
	case string:
		return x
	case map[string]any, []any:
		b, err := json.Marshal(x)
		if err != nil {
			return ""
		}
		return string(b)
	}
	return fmt.Sprint(i)
}
