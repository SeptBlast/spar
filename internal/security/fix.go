package security

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/SeptBlast/spar/internal/resources"
)

// Suggestion is the suggested change for one finding.
type Suggestion struct {
	// Object is the changed copy of the object, or the new object to create.
	Object *unstructured.Unstructured
	// Created means Object is new, not an edit of the checked object.
	Created bool
	// Editable means an edit of the object can be saved: a Pod's or Job's
	// spec cannot be changed, and a new object has nothing to replace.
	Editable bool
}

// Targets reports whether check can find objects of gvr.
func Targets(check string, gvr resources.GVR) bool {
	for _, c := range podChecks {
		if c.ID == check {
			if gvr == Pods {
				return true
			}
			for _, w := range workloadKinds {
				if w.gvr == gvr {
					return true
				}
			}
		}
	}
	for _, c := range objectChecks {
		if c.ID == check {
			for _, t := range c.targets {
				if t.gvr == gvr {
					return true
				}
			}
		}
	}
	return false
}

// Fix suggests the change that makes u pass check; u is not modified. ok is
// false when u does not fail the check.
func Fix(check string, u *unstructured.Unstructured) (s Suggestion, ok bool) {
	kind := u.GetKind()
	out := u.DeepCopy()
	editable := kind != "Pod" && kind != "Job"
	for _, c := range podChecks {
		if c.ID != check {
			continue
		}
		spec := specMap(out, kind)
		p, typed := typedSpec(spec, kind)
		if !typed || c.detect(p) == "" {
			return Suggestion{}, false
		}
		c.fix(spec, p)
		return Suggestion{Object: out, Editable: editable}, true
	}
	for _, c := range objectChecks {
		if c.ID != check {
			continue
		}
		// Whether a namespace has a policy is the scan's to know.
		if _, _, failed := c.detect(Objects{NetworkPolicies: nil}, out); !failed {
			return Suggestion{}, false
		}
		if created := c.fix(out); created != nil {
			return Suggestion{Object: created, Created: true}, true
		}
		return Suggestion{Object: out, Editable: editable}, true
	}
	return Suggestion{}, false
}

// MayHoldPlaceholder reports the resources whose suggested fixes leave a
// placeholder: workloads and roles.
func MayHoldPlaceholder(gvr resources.GVR) bool {
	return Targets("latest-tag", gvr) || Targets("wildcard-rbac", gvr)
}
