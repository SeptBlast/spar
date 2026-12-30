package resources

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMaskExposedSecrets(t *testing.T) {
	report := func() map[string]any {
		return map[string]any{
			"metadata": map[string]any{"annotations": map[string]any{"kubectl.kubernetes.io/last-applied-configuration": "AKIA"}},
			"report":   map[string]any{"secrets": []any{map[string]any{"match": "AKIA", "ruleID": "r"}}},
		}
	}
	gvr := GVR{Group: "aquasecurity.github.io", Version: "v1alpha1", Resource: "exposedsecretreports"}
	got := report()
	assert.False(t, HasMaskedExposedSecret(gvr, got))
	MaskExposedSecrets(gvr, got)
	assert.Equal(t, map[string]any{
		"metadata": map[string]any{"annotations": map[string]any{}},
		"report":   map[string]any{"secrets": []any{map[string]any{"match": Mask, "ruleID": "r"}}},
	}, got)
	assert.True(t, HasMaskedExposedSecret(gvr, got))

	// Other objects with the same shape are left alone.
	other := report()
	MaskExposedSecrets(GVR{Group: "example.com", Resource: "exposedsecretreports"}, other)
	assert.Equal(t, report(), other)
}
