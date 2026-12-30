package resources

import (
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Status classes returned by Status.
const (
	StatusOK      = "ok"
	StatusWarn    = "warn"
	StatusError   = "error"
	StatusPending = "pending"
)

var podErrorTexts = map[string]bool{
	"CrashLoopBackOff": true, "Error": true, "ImagePullBackOff": true, "ErrImagePull": true,
	"OOMKilled": true, "Failed": true, "Evicted": true, "CreateContainerConfigError": true,
	"CreateContainerError": true, "InvalidImageName": true, "RunContainerError": true,
	"ErrImageNeverPull": true, "ImageInspectError": true, "RegistryUnavailable": true,
	"CreatePodSandboxError": true, "PostStartHookError": true, "StartError": true,
}

var podPendingTexts = map[string]bool{
	"Pending": true, "ContainerCreating": true, "PodInitializing": true, "Terminating": true,
}

// PodPhaseText returns the text kubectl prints in the STATUS column of a pod.
func PodPhaseText(u *unstructured.Unstructured) string {
	reason, _, _ := unstructured.NestedString(u.Object, "status", "phase")
	if r, ok, _ := unstructured.NestedString(u.Object, "status", "reason"); ok && r != "" {
		reason = r
	}

	initList, _, _ := unstructured.NestedSlice(u.Object, "spec", "initContainers")
	initStatuses, _, _ := unstructured.NestedSlice(u.Object, "status", "initContainerStatuses")
	sidecars := sidecarNames(initList)
	initializing := false
	for i, raw := range initStatuses {
		cs, _ := raw.(map[string]any)
		// A started native sidecar no longer holds up initialization.
		if name, _ := cs["name"].(string); sidecars[name] && cs["started"] == true {
			continue
		}
		if term, ok, _ := unstructured.NestedMap(cs, "state", "terminated"); ok {
			code, _, _ := unstructured.NestedInt64(term, "exitCode")
			if code == 0 {
				continue
			}
			initializing = true
			reason = "Init:" + terminatedText(term)
			break
		}
		if w, ok, _ := unstructured.NestedMap(cs, "state", "waiting"); ok {
			if r, _ := w["reason"].(string); r != "" && r != "PodInitializing" {
				initializing = true
				reason = "Init:" + r
				break
			}
		}
		initializing = true
		reason = fmt.Sprintf("Init:%d/%d", i, len(initList))
		break
	}

	if !initializing || initialized(u) {
		statuses, _, _ := unstructured.NestedSlice(u.Object, "status", "containerStatuses")
		for i := len(statuses) - 1; i >= 0; i-- {
			cs, _ := statuses[i].(map[string]any)
			if w, ok, _ := unstructured.NestedMap(cs, "state", "waiting"); ok {
				if r, _ := w["reason"].(string); r != "" {
					reason = r
					continue
				}
			}
			if term, ok, _ := unstructured.NestedMap(cs, "state", "terminated"); ok {
				reason = terminatedText(term)
			}
		}
	}

	if u.GetDeletionTimestamp() != nil {
		return "Terminating"
	}
	if reason == "" {
		return "Unknown"
	}
	return reason
}

func terminatedText(term map[string]any) string {
	if r, _ := term["reason"].(string); r != "" {
		return r
	}
	if sig, _, _ := unstructured.NestedInt64(term, "signal"); sig != 0 {
		return fmt.Sprintf("Signal:%d", sig)
	}
	code, _, _ := unstructured.NestedInt64(term, "exitCode")
	return fmt.Sprintf("ExitCode:%d", code)
}

// sidecarNames returns the native sidecars among a pod spec's init
// containers: those with restartPolicy Always.
func sidecarNames(initList []any) map[string]bool {
	var out map[string]bool
	for _, raw := range initList {
		c, _ := raw.(map[string]any)
		if name, _ := c["name"].(string); c["restartPolicy"] == "Always" {
			if out == nil {
				out = map[string]bool{}
			}
			out[name] = true
		}
	}
	return out
}

func initialized(u *unstructured.Unstructured) bool {
	for _, c := range conditions(u) {
		if c["type"] == "Initialized" {
			return c["status"] == "True"
		}
	}
	return false
}

// podReady returns ready and total container counts, native sidecars
// included.
func podReady(u *unstructured.Unstructured) (ready, total int) {
	spec, _, _ := unstructured.NestedSlice(u.Object, "spec", "containers")
	total = len(spec)
	statuses, _, _ := unstructured.NestedSlice(u.Object, "status", "containerStatuses")
	for _, raw := range statuses {
		cs, _ := raw.(map[string]any)
		if b, _ := cs["ready"].(bool); b {
			ready++
		}
	}
	if total == 0 {
		total = len(statuses)
	}
	initList, _, _ := unstructured.NestedSlice(u.Object, "spec", "initContainers")
	sidecars := sidecarNames(initList)
	if len(sidecars) == 0 {
		return ready, total
	}
	total += len(sidecars)
	initStatuses, _, _ := unstructured.NestedSlice(u.Object, "status", "initContainerStatuses")
	for _, raw := range initStatuses {
		cs, _ := raw.(map[string]any)
		if name, _ := cs["name"].(string); sidecars[name] && cs["started"] == true && cs["ready"] == true {
			ready++
		}
	}
	return ready, total
}

// podRestarts counts the restarts of the containers and native sidecars.
func podRestarts(u *unstructured.Unstructured) int64 {
	var n int64
	statuses, _, _ := unstructured.NestedSlice(u.Object, "status", "containerStatuses")
	for _, raw := range statuses {
		cs, _ := raw.(map[string]any)
		n += toInt(cs["restartCount"])
	}
	initList, _, _ := unstructured.NestedSlice(u.Object, "spec", "initContainers")
	sidecars := sidecarNames(initList)
	if len(sidecars) == 0 {
		return n
	}
	initStatuses, _, _ := unstructured.NestedSlice(u.Object, "status", "initContainerStatuses")
	for _, raw := range initStatuses {
		cs, _ := raw.(map[string]any)
		if name, _ := cs["name"].(string); sidecars[name] {
			n += toInt(cs["restartCount"])
		}
	}
	return n
}

// nodeStatusText returns Ready/NotReady/Unknown, with ",SchedulingDisabled"
// appended for cordoned nodes.
func nodeStatusText(u *unstructured.Unstructured) string {
	text := "Unknown"
	for _, c := range conditions(u) {
		if c["type"] == "Ready" {
			switch c["status"] {
			case "True":
				text = "Ready"
			case "False":
				text = "NotReady"
			}
		}
	}
	if b, _, _ := unstructured.NestedBool(u.Object, "spec", "unschedulable"); b {
		text += ",SchedulingDisabled"
	}
	return text
}

func conditions(u *unstructured.Unstructured) []map[string]any {
	raw, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		if m, ok := r.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// Status classifies an object as ok, warn, error or pending for row colouring.
func Status(u *unstructured.Unstructured) string {
	if s, ok := gitopsStatus(u); ok {
		return s
	}
	switch u.GetKind() {
	case "Pod":
		return podStatus(u)
	case "Node":
		text := nodeStatusText(u)
		switch {
		case strings.HasPrefix(text, "NotReady"), strings.HasPrefix(text, "Unknown"):
			return StatusError
		case strings.HasSuffix(text, "SchedulingDisabled"):
			return StatusWarn
		}
		return StatusOK
	case "Deployment", "StatefulSet", "DaemonSet":
		ready, desired := workloadReady(u)
		if ready < desired {
			return StatusWarn
		}
		return StatusOK
	}
	for _, c := range conditions(u) {
		if c["type"] == "Ready" && c["status"] == "False" {
			return StatusError
		}
	}
	return StatusOK
}

// podStatus is the worse of what the STATUS text says and what any waiting
// container says: the text shows one container and can hide a failing one.
func podStatus(u *unstructured.Unstructured) string {
	// Whatever status.reason says, a Failed pod has failed.
	if phase, _, _ := unstructured.NestedString(u.Object, "status", "phase"); phase == "Failed" {
		return StatusError
	}
	text := PodPhaseText(u)
	if text == "Terminating" {
		return StatusPending
	}
	waiting := waitingStatus(u)
	rest, isInit := strings.CutPrefix(text, "Init:")
	switch {
	case waiting == StatusError || podErrorTexts[rest]:
		return StatusError
	case waiting == StatusWarn:
		return StatusWarn
	case isInit || podPendingTexts[text]:
		return StatusPending
	case text == "Running":
		if ready, total := podReady(u); ready < total {
			return StatusWarn
		}
	}
	return StatusOK
}

// waitingStatus classifies the waiting reasons of every container: error for
// known failures, warn for reasons this code does not know, "" for none or
// the ordinary start-up reasons.
func waitingStatus(u *unstructured.Unstructured) string {
	worst := ""
	for _, field := range []string{"initContainerStatuses", "containerStatuses"} {
		statuses, _, _ := unstructured.NestedSlice(u.Object, "status", field)
		for _, raw := range statuses {
			cs, _ := raw.(map[string]any)
			r, _, _ := unstructured.NestedString(cs, "state", "waiting", "reason")
			switch {
			case podErrorTexts[r]:
				return StatusError
			case r != "" && !podPendingTexts[r]:
				worst = StatusWarn
			}
		}
	}
	return worst
}

// workloadReady returns ready and desired counts for apps workloads.
func workloadReady(u *unstructured.Unstructured) (ready, desired int64) {
	if u.GetKind() == "DaemonSet" {
		desired, _, _ = unstructured.NestedInt64(u.Object, "status", "desiredNumberScheduled")
		ready, _, _ = unstructured.NestedInt64(u.Object, "status", "numberReady")
		return ready, desired
	}
	desired = 1
	if d, ok, _ := unstructured.NestedInt64(u.Object, "spec", "replicas"); ok {
		desired = d
	}
	ready, _, _ = unstructured.NestedInt64(u.Object, "status", "readyReplicas")
	return ready, desired
}
