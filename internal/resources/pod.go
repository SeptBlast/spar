package resources

import (
	"fmt"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// ContainerState is one container of a pod as the Containers column draws
// it (spec §6.5). State is running, waiting or terminated, or empty when
// the kubelet has not reported the container yet. Sidecar marks a native
// sidecar init container (restartPolicy: Always), coloured like a main
// container.
type ContainerState struct {
	Name     string `json:"name"`
	Init     bool   `json:"init"`
	Sidecar  bool   `json:"sidecar,omitempty"`
	State    string `json:"state"`
	Ready    bool   `json:"ready"`
	Reason   string `json:"reason"`
	ExitCode int32  `json:"exitCode"`
	Restarts int32  `json:"restarts"`
}

// OwnerLink is an object's controller owner reference.
type OwnerLink struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
}

// ControllerOwner returns the controller owner reference of u, or nil.
func ControllerOwner(u *unstructured.Unstructured) *OwnerLink {
	for _, r := range u.GetOwnerReferences() {
		if r.Controller != nil && *r.Controller {
			return &OwnerLink{APIVersion: r.APIVersion, Kind: r.Kind, Name: r.Name}
		}
	}
	return nil
}

func controlledByText(u *unstructured.Unstructured) string {
	if o := ControllerOwner(u); o != nil {
		return o.Kind + "/" + o.Name
	}
	return ""
}

// statusesByName indexes a pod's container statuses list by container name.
func statusesByName(u *unstructured.Unstructured, field string) map[string]map[string]any {
	raw, _, _ := unstructured.NestedSlice(u.Object, "status", field)
	out := make(map[string]map[string]any, len(raw))
	for _, r := range raw {
		if cs, ok := r.(map[string]any); ok {
			if n, _ := cs["name"].(string); n != "" {
				out[n] = cs
			}
		}
	}
	return out
}

// PodContainers returns the pod's containers in spec order, init
// containers first, each with its reported state.
func PodContainers(u *unstructured.Unstructured) []ContainerState {
	out := []ContainerState{}
	add := func(specField, statusField string, init bool) {
		spec, _, _ := unstructured.NestedSlice(u.Object, "spec", specField)
		st := statusesByName(u, statusField)
		for _, raw := range spec {
			c, _ := raw.(map[string]any)
			name, _ := c["name"].(string)
			cs := ContainerState{Name: name, Init: init}
			if init {
				rp, _ := c["restartPolicy"].(string)
				cs.Sidecar = rp == "Always"
			}
			if s, ok := st[name]; ok {
				fillState(&cs, s)
			}
			out = append(out, cs)
		}
	}
	add("initContainers", "initContainerStatuses", true)
	add("containers", "containerStatuses", false)
	return out
}

func fillState(cs *ContainerState, s map[string]any) {
	cs.Ready, _ = s["ready"].(bool)
	cs.Restarts = int32(toInt(s["restartCount"]))
	switch {
	case has(s, "state", "running"):
		cs.State = "running"
	case has(s, "state", "waiting"):
		cs.State = "waiting"
		cs.Reason, _, _ = unstructured.NestedString(s, "state", "waiting", "reason")
	case has(s, "state", "terminated"):
		cs.State = "terminated"
		cs.Reason, _, _ = unstructured.NestedString(s, "state", "terminated", "reason")
		code, _, _ := unstructured.NestedFieldNoCopy(s, "state", "terminated", "exitCode")
		cs.ExitCode = int32(toInt(code))
	}
}

func has(m map[string]any, path ...string) bool {
	_, ok, _ := unstructured.NestedMap(m, path...)
	return ok
}

var warnWaitingReasons = map[string]bool{"CrashLoopBackOff": true, "ImagePullBackOff": true, "ErrImagePull": true}

// PodWarning returns the server-side reasons a pod deserves the ⚠ marker,
// or "". In priority order: a container in CrashLoopBackOff,
// ImagePullBackOff or ErrImagePull; Evicted; a container whose last
// termination was OOMKilled. "Ready=False for more than five minutes"
// ranks between the first two, but depends on the clock, so the UI judges
// it live from PodNotReadySince. Warning events are not consulted.
func PodWarning(u *unstructured.Unstructured) string {
	statuses := func(field string) []map[string]any {
		raw, _, _ := unstructured.NestedSlice(u.Object, "status", field)
		out := make([]map[string]any, 0, len(raw))
		for _, r := range raw {
			if m, ok := r.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	all := append(statuses("initContainerStatuses"), statuses("containerStatuses")...)
	for _, cs := range all {
		r, _, _ := unstructured.NestedString(cs, "state", "waiting", "reason")
		if warnWaitingReasons[r] {
			return fmt.Sprintf("%s: container %s", r, cs["name"])
		}
	}
	if r, _, _ := unstructured.NestedString(u.Object, "status", "reason"); r == "Evicted" {
		if m, _, _ := unstructured.NestedString(u.Object, "status", "message"); m != "" {
			return "Evicted: " + m
		}
		return "Evicted"
	}
	for _, cs := range all {
		if r, _, _ := unstructured.NestedString(cs, "lastState", "terminated", "reason"); r == "OOMKilled" {
			return fmt.Sprintf("OOMKilled: container %s (last termination)", cs["name"])
		}
	}
	return ""
}

// PodNotReadySince returns the lastTransitionTime (RFC 3339) of a pod's
// Ready=False condition, or "" when it is ready, has no such condition, or
// has finished (Failed or Succeeded pods are never ready again).
func PodNotReadySince(u *unstructured.Unstructured) string {
	phase, _, _ := unstructured.NestedString(u.Object, "status", "phase")
	if phase == "Failed" || phase == "Succeeded" {
		return ""
	}
	for _, c := range conditions(u) {
		if c["type"] == "Ready" && c["status"] == "False" {
			s, _ := c["lastTransitionTime"].(string)
			return s
		}
	}
	return ""
}
