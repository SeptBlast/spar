package resources

import (
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// API groups of the GitOps tools (spec §6.8).
const (
	ArgoGroup          = "argoproj.io"
	FluxKustomizeGroup = "kustomize.toolkit.fluxcd.io"
	FluxHelmGroup      = "helm.toolkit.fluxcd.io"
	FluxSourceGroup    = "source.toolkit.fluxcd.io"
)

// FluxResources are the Flux resources Spar shows, by API group.
var FluxResources = map[string][]string{
	FluxKustomizeGroup: {"kustomizations"},
	FluxHelmGroup:      {"helmreleases"},
	FluxSourceGroup:    {"gitrepositories", "ocirepositories", "helmrepositories"},
}

// inClusterServer is the address Argo CD gives the cluster it runs in.
const inClusterServer = "https://kubernetes.default.svc"

// gitopsColumns take precedence over the CRDs' printer columns, which differ
// between releases and leave out most of what these views show.
var gitopsColumns = map[schema.GroupKind][]ColumnDef{
	{Group: ArgoGroup, Kind: "Application"}: {
		col("Sync", tString, field("status", "sync", "status")),
		col("Health", tString, field("status", "health", "status")),
		col("Revision", tString, argoRevision),
		col("Target", tString, argoTarget),
		col("Last Sync", tDate, field("status", "operationState", "finishedAt")),
		col("Operation", tString, argoOperation),
	},
	{Group: ArgoGroup, Kind: "ApplicationSet"}: {
		col("Status", tString, appSetStatus),
		col("Project", tString, field("spec", "template", "spec", "project")),
		col("Apps", tInt, func(u *unstructured.Unstructured) string {
			r, _, _ := unstructured.NestedSlice(u.Object, "status", "resources")
			return strconv.Itoa(len(r))
		}),
		col("Message", tString, appSetMessage),
	},
	{Group: FluxKustomizeGroup, Kind: "Kustomization"}: fluxColumns(
		func(u *unstructured.Unstructured) string { return str(u, "status", "lastAppliedRevision") },
		func(u *unstructured.Unstructured) string {
			// Failed reconciliations are in the history too.
			return appliedTime(u, "lastReconciled", func(entry map[string]any) bool {
				return entry["lastReconciledStatus"] == "ReconciliationSucceeded"
			})
		}),
	{Group: FluxHelmGroup, Kind: "HelmRelease"}: fluxColumns(
		func(u *unstructured.Unstructured) string {
			if v := firstString(u, "chartVersion", "status", "history"); v != "" {
				return v
			}
			if v := str(u, "status", "lastAppliedRevision"); v != "" {
				return v
			}
			return str(u, "status", "lastAttemptedRevision")
		},
		func(u *unstructured.Unstructured) string {
			return appliedTime(u, "lastDeployed", func(entry map[string]any) bool {
				return entry["status"] == "deployed" || entry["status"] == "superseded"
			})
		}),
	{Group: FluxSourceGroup, Kind: "GitRepository"}:  sourceColumns,
	{Group: FluxSourceGroup, Kind: "OCIRepository"}:  sourceColumns,
	{Group: FluxSourceGroup, Kind: "HelmRepository"}: sourceColumns,
}

var sourceColumns = fluxColumns(
	func(u *unstructured.Unstructured) string { return str(u, "status", "artifact", "revision") },
	func(u *unstructured.Unstructured) string { return str(u, "status", "artifact", "lastUpdateTime") })

func fluxColumns(revision, applied func(*unstructured.Unstructured) string) []ColumnDef {
	return []ColumnDef{
		col("Ready", tString, func(u *unstructured.Unstructured) string { return FluxStateOf(u).Ready }),
		col("Revision", tString, func(u *unstructured.Unstructured) string { return shortRevision(revision(u)) }),
		col("Last Applied", tDate, applied),
		col("Suspended", tString, func(u *unstructured.Unstructured) string {
			if FluxStateOf(u).Suspended {
				return "Yes"
			}
			return ""
		}),
		col("Message", tString, func(u *unstructured.Unstructured) string { return FluxStateOf(u).Message }),
	}
}

func str(u *unstructured.Unstructured, path ...string) string {
	s, _, _ := unstructured.NestedString(u.Object, path...)
	return s
}

// firstString is key of the first entry of the list at path.
func firstString(u *unstructured.Unstructured, key string, path ...string) string {
	list, _, _ := unstructured.NestedSlice(u.Object, path...)
	if len(list) == 0 {
		return ""
	}
	m, _ := list[0].(map[string]any)
	s, _ := m[key].(string)
	return s
}

// shortRevision cuts a commit or digest hash ("abc…", "main@sha1:abc…") to 12
// characters; chart versions and tags stay whole.
func shortRevision(rev string) string {
	const short = 12
	i := strings.LastIndexByte(rev, ':') + 1
	hash := rev[i:]
	if len(hash) < 40 || strings.Trim(hash, "0123456789abcdef") != "" {
		return rev
	}
	return rev[:i+short]
}

func argoRevision(u *unstructured.Unstructured) string {
	if r := str(u, "status", "sync", "revision"); r != "" {
		return shortRevision(r)
	}
	revs, _, _ := unstructured.NestedStringSlice(u.Object, "status", "sync", "revisions")
	for i, r := range revs {
		revs[i] = shortRevision(r)
	}
	return strings.Join(revs, ",")
}

// argoTarget is the destination "cluster/namespace".
func argoTarget(u *unstructured.Unstructured) string {
	cluster := str(u, "spec", "destination", "name")
	if cluster == "" {
		cluster = str(u, "spec", "destination", "server")
		if cluster == inClusterServer {
			cluster = "in-cluster"
		}
	}
	ns := str(u, "spec", "destination", "namespace")
	if cluster == "" && ns == "" {
		return ""
	}
	return cluster + "/" + ns
}

// ArgoComparisonError is the message of the condition saying Argo CD could not
// compare an Application with its source.
func ArgoComparisonError(u *unstructured.Unstructured) (message string, failed bool) {
	for _, c := range conditions(u) {
		if c["type"] == "ComparisonError" || c["type"] == "InvalidSpecError" {
			message, _ = c["message"].(string)
			return message, true
		}
	}
	return "", false
}

// ArgoOperationRunning reports whether an operation (a sync or a rollback) is
// requested or shown as under way on an Application.
func ArgoOperationRunning(u *unstructured.Unstructured) bool {
	if _, ok := u.Object["operation"].(map[string]any); ok {
		return true
	}
	switch str(u, "status", "operationState", "phase") {
	case "Running", "Terminating":
		return true
	}
	return false
}

func argoOperation(u *unstructured.Unstructured) string {
	phase := str(u, "status", "operationState", "phase")
	if _, requested := u.Object["operation"].(map[string]any); requested && phase != "Running" && phase != "Terminating" {
		return "Pending"
	}
	return phase
}

// ArgoMessage is why an Application is in its state, from the controller: its
// first condition, else its health message, else a failed operation's.
func ArgoMessage(u *unstructured.Unstructured) string {
	if m := firstString(u, "message", "status", "conditions"); m != "" {
		return m
	}
	if m := str(u, "status", "health", "message"); m != "" {
		return m
	}
	switch str(u, "status", "operationState", "phase") {
	case "Failed", "Error":
		return str(u, "status", "operationState", "message")
	}
	return ""
}

func appSetCondition(u *unstructured.Unstructured, typ string) map[string]any {
	for _, c := range conditions(u) {
		if c["type"] == typ {
			return c
		}
	}
	return nil
}

func appSetStatus(u *unstructured.Unstructured) string {
	if c := appSetCondition(u, "ErrorOccurred"); c != nil && c["status"] == "True" {
		return "Error"
	}
	if c := appSetCondition(u, "ResourcesUpToDate"); c != nil && c["status"] == "True" {
		return "Up to date"
	}
	return ""
}

func appSetMessage(u *unstructured.Unstructured) string {
	m, _ := appSetCondition(u, "ErrorOccurred")["message"].(string)
	return m
}

// FluxState is what a Flux object's controller reports about it.
type FluxState struct {
	// Ready is the Ready condition's status ("True", "False", "Unknown"), or
	// "" when there is none (an OCI HelmRepository is never reconciled).
	Ready   string
	Stalled bool
	// Message is the Stalled condition's when stalled, else Ready's.
	Message   string
	Suspended bool
}

// FluxStateOf reads u's conditions and suspend flag.
func FluxStateOf(u *unstructured.Unstructured) FluxState {
	var s FluxState
	s.Suspended, _, _ = unstructured.NestedBool(u.Object, "spec", "suspend")
	stalled := ""
	for _, c := range conditions(u) {
		status, _ := c["status"].(string)
		message, _ := c["message"].(string)
		switch c["type"] {
		case "Ready":
			s.Ready, s.Message = status, message
		case "Stalled":
			if status == "True" {
				s.Stalled, stalled = true, message
			}
		}
	}
	if s.Stalled {
		s.Message = stalled
	}
	return s
}

// appliedTime is key of the newest status.history entry that succeeded, else
// when the object last became Ready.
func appliedTime(u *unstructured.Unstructured, key string, succeeded func(map[string]any) bool) string {
	history, _, _ := unstructured.NestedSlice(u.Object, "status", "history")
	for _, raw := range history {
		if entry, _ := raw.(map[string]any); succeeded(entry) {
			t, _ := entry[key].(string)
			return t
		}
	}
	for _, c := range conditions(u) {
		if c["type"] == "Ready" && c["status"] == "True" {
			t, _ := c["lastTransitionTime"].(string)
			return t
		}
	}
	return ""
}

// gitopsStatus colours a GitOps row; ok is false for other kinds.
func gitopsStatus(u *unstructured.Unstructured) (status string, ok bool) {
	gk := u.GroupVersionKind().GroupKind()
	if _, known := gitopsColumns[gk]; !known {
		return "", false
	}
	if gk.Group == ArgoGroup {
		if gk.Kind == "ApplicationSet" {
			if appSetStatus(u) == "Error" {
				return StatusError, true
			}
			return StatusOK, true
		}
		sync, health := str(u, "status", "sync", "status"), str(u, "status", "health", "status")
		switch {
		case health == "Degraded" || health == "Missing":
			return StatusError, true
		case sync == "OutOfSync" || health == "Suspended":
			return StatusWarn, true
		case health == "Progressing" || ArgoOperationRunning(u):
			return StatusPending, true
		}
		return StatusOK, true
	}
	switch s := FluxStateOf(u); {
	case s.Stalled || s.Ready == "False":
		return StatusError, true
	case s.Suspended:
		return StatusWarn, true
	case s.Ready == "Unknown":
		return StatusPending, true
	}
	return StatusOK, true
}
