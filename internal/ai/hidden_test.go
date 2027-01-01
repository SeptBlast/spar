package ai

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func specBlock(t *testing.T, spec map[string]any, extra ...*regexp.Regexp) Block {
	t.Helper()
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Widget",
		"metadata": map[string]any{"name": "w", "managedFields": []any{}, "annotations": map[string]any{lastAppliedAnnotation: "{}"}},
		"spec":     spec,
		"status":   map[string]any{"token": "in status only"},
	}}
	blocks, err := BuildContext(context.Background(), Evidence{Spec: obj}, 100_000, extra)
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	return blocks[0]
}

func TestBuildContext_LongKeyIsTruncation(t *testing.T) {
	assert.True(t, specBlock(t, map[string]any{strings.Repeat("k", maxLineBytes+1): "v"}).Truncated)
}

func TestBuildContext_SaysWhenValuesAreHidden(t *testing.T) {
	plain := map[string]any{"replicas": int64(2), "image": "nginx:1"}
	assert.False(t, specBlock(t, plain).Hidden, "what Apply keeps itself is not hidden")
	for name, spec := range map[string]map[string]any{
		"by name":    {"env": []any{map[string]any{"name": "DB_PASSWORD", "value": "hunter2"}}},
		"by pattern": {"note": "postgres://u:hunter2@db/x"},
		"in a key":   {"AKIAIOSFODNN7EXAMPLE": "x"},
	} {
		assert.True(t, specBlock(t, spec).Hidden, name)
	}
	assert.True(t, specBlock(t, plain, regexp.MustCompile("nginx")).Hidden, "a user pattern")
}
