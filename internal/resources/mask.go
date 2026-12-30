package resources

import "strings"

// Mask is shown instead of a secret value.
const Mask = "***"

// trivyGroup is the Trivy Operator's API group.
const trivyGroup = "aquasecurity.github.io"

// exposedSecrets returns the findings of an exposed-secret report of gvr.
func exposedSecrets(gvr GVR, obj map[string]any) []any {
	if gvr.Group != trivyGroup || !strings.HasSuffix(gvr.Resource, "exposedsecretreports") {
		return nil
	}
	report, _ := obj["report"].(map[string]any)
	secrets, _ := report["secrets"].([]any)
	return secrets
}

// MaskExposedSecrets masks, in place, the matched text of a Trivy Operator
// exposed-secret report, and drops the annotation that would repeat it. Other
// objects are left alone.
func MaskExposedSecrets(gvr GVR, obj map[string]any) {
	found := exposedSecrets(gvr, obj)
	if found == nil {
		return
	}
	for _, v := range found {
		if s, ok := v.(map[string]any); ok && s["match"] != nil {
			s["match"] = Mask
		}
	}
	metadata, _ := obj["metadata"].(map[string]any)
	annotations, _ := metadata["annotations"].(map[string]any)
	delete(annotations, "kubectl.kubernetes.io/last-applied-configuration")
}

// HasMaskedExposedSecret reports a report whose matched text is still the
// mask, which saving would store.
func HasMaskedExposedSecret(gvr GVR, obj map[string]any) bool {
	for _, v := range exposedSecrets(gvr, obj) {
		if s, ok := v.(map[string]any); ok && s["match"] == Mask {
			return true
		}
	}
	return false
}
