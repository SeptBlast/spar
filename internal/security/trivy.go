package security

import (
	"cmp"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/SeptBlast/spar/internal/stream"
)

// TrivyGroup is the API group of the Trivy Operator's reports.
const TrivyGroup = "aquasecurity.github.io"

// maxReportItems bounds one report's drill-down.
const maxReportItems = 2000

// Report types.
const (
	Vulnerabilities = "vulnerability"
	ConfigAudit     = "config-audit"
	ExposedSecrets  = "exposed-secret"
	RBACAssessment  = "rbac-assessment"
)

// TrivyResource is one kind of Trivy Operator report.
type TrivyResource struct {
	Resource string
	Type     string
	// items is the field of report that lists the findings.
	items string
}

// TrivyResources are the report kinds Spar reads.
var TrivyResources = []TrivyResource{
	{"vulnerabilityreports", Vulnerabilities, "vulnerabilities"},
	{"configauditreports", ConfigAudit, "checks"},
	{"exposedsecretreports", ExposedSecrets, "secrets"},
	{"rbacassessmentreports", RBACAssessment, "checks"},
}

// TrivyResourceFor finds the report kind served as resource.
func TrivyResourceFor(resource string) (TrivyResource, bool) {
	i := slices.IndexFunc(TrivyResources, func(r TrivyResource) bool { return r.Resource == resource })
	if i < 0 {
		return TrivyResource{}, false
	}
	return TrivyResources[i], true
}

// Counts are findings by severity.
type Counts struct {
	Critical int `json:"critical"`
	High     int `json:"high"`
	Medium   int `json:"medium"`
	Low      int `json:"low"`
	Unknown  int `json:"unknown"`
}

// Report is one Trivy Operator report without its findings.
type Report struct {
	Ref  stream.ObjectRef `json:"ref"`
	Type string           `json:"type"`
	// WorkloadKind and WorkloadName are what was scanned.
	WorkloadKind string `json:"workloadKind"`
	WorkloadName string `json:"workloadName"`
	Container    string `json:"container"`
	// Image is empty for reports about an object's configuration.
	Image  string `json:"image"`
	Counts Counts `json:"counts"`
}

// ReportItem is one finding of a report. An exposed secret's match is never
// included.
type ReportItem struct {
	ID        string `json:"id"`
	Severity  string `json:"severity"`
	Title     string `json:"title"`
	Detail    string `json:"detail"`
	Package   string `json:"package"`
	Installed string `json:"installed"`
	Fixed     string `json:"fixed"`
	Target    string `json:"target"`
	Link      string `json:"link"`
}

// ReportDetail is a report with its findings, most severe first.
type ReportDetail struct {
	Report
	Items []ReportItem `json:"items"`
	// Truncated is how many findings are left out of Items.
	Truncated int `json:"truncated"`
}

func str(m map[string]any, path ...string) string {
	s, _, _ := unstructured.NestedString(m, path...)
	return s
}

func count(u *unstructured.Unstructured, field string) int {
	n, _, _ := unstructured.NestedFieldNoCopy(u.Object, "report", "summary", field)
	switch v := n.(type) {
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return 0
}

// ReadReport summarises one report object.
func ReadReport(ref stream.ObjectRef, typ string, u *unstructured.Unstructured) Report {
	label := func(key string) string {
		key = "trivy-operator." + key
		// Values too long for a label are kept in an annotation.
		return cmp.Or(u.GetLabels()[key], u.GetAnnotations()[key])
	}
	r := Report{
		Ref: ref, Type: typ,
		WorkloadKind: label("resource.kind"), WorkloadName: label("resource.name"), Container: label("container.name"),
		Counts: Counts{
			Critical: count(u, "criticalCount"), High: count(u, "highCount"), Medium: count(u, "mediumCount"),
			Low: count(u, "lowCount"), Unknown: count(u, "unknownCount"),
		},
	}
	if owner := metav1.GetControllerOfNoCopy(u); owner != nil {
		r.WorkloadKind, r.WorkloadName = cmp.Or(r.WorkloadKind, owner.Kind), cmp.Or(r.WorkloadName, owner.Name)
	}
	if repo := str(u.Object, "report", "artifact", "repository"); repo != "" {
		if server := str(u.Object, "report", "registry", "server"); server != "" {
			repo = server + "/" + repo
		}
		if tag := str(u.Object, "report", "artifact", "tag"); tag != "" {
			repo += ":" + tag
		} else if digest := str(u.Object, "report", "artifact", "digest"); digest != "" {
			repo += "@" + digest
		}
		r.Image = repo
	}
	return r
}

// ReadReportDetail reads a report and its findings.
func ReadReportDetail(ref stream.ObjectRef, t TrivyResource, u *unstructured.Unstructured) ReportDetail {
	d := ReportDetail{Report: ReadReport(ref, t.Type, u), Items: []ReportItem{}}
	raw, _, _ := unstructured.NestedFieldNoCopy(u.Object, "report", t.items)
	items, _ := raw.([]any)
	for _, v := range items {
		m, ok := v.(map[string]any)
		// A passed check is not a finding.
		if !ok || m["success"] == true {
			continue
		}
		var messages []string
		if l, _, err := unstructured.NestedStringSlice(m, "messages"); err == nil {
			messages = l
		}
		d.Items = append(d.Items, ReportItem{
			ID:        cmp.Or(str(m, "vulnerabilityID"), str(m, "checkID"), str(m, "ruleID")),
			Severity:  strings.ToLower(str(m, "severity")),
			Title:     str(m, "title"),
			Detail:    cmp.Or(strings.Join(messages, "; "), str(m, "description"), str(m, "category")),
			Package:   str(m, "resource"),
			Installed: str(m, "installedVersion"),
			Fixed:     str(m, "fixedVersion"),
			Target:    str(m, "target"),
			Link:      str(m, "primaryLink"),
		})
	}
	rank := func(s string) int {
		if n, ok := severityRank[s]; ok {
			return n
		}
		return len(severityRank)
	}
	slices.SortStableFunc(d.Items, func(a, b ReportItem) int {
		return cmp.Or(cmp.Compare(rank(a.Severity), rank(b.Severity)), cmp.Compare(a.ID, b.ID))
	})
	if len(d.Items) > maxReportItems {
		d.Truncated = len(d.Items) - maxReportItems
		d.Items = d.Items[:maxReportItems]
	}
	return d
}
