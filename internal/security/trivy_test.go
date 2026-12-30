package security

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/stream"
)

const vulnReport = `
apiVersion: aquasecurity.github.io/v1alpha1
kind: VulnerabilityReport
metadata:
  name: replicaset-web-app
  namespace: shop
  labels:
    trivy-operator.resource.kind: ReplicaSet
    trivy-operator.container.name: app
  annotations:
    trivy-operator.resource.name: web-7d9
report:
  registry: {server: index.docker.io}
  artifact: {repository: library/nginx, tag: "1.25"}
  summary: {criticalCount: 1, highCount: 2, mediumCount: 0, lowCount: 1, unknownCount: 3}
  vulnerabilities:
  - {vulnerabilityID: CVE-2, severity: LOW, resource: zlib, installedVersion: "1.0"}
  - {vulnerabilityID: CVE-1, severity: CRITICAL, resource: openssl, installedVersion: "3.0", fixedVersion: "3.1", title: Overflow, primaryLink: "https://avd.example/CVE-1"}
`

func TestReadReport(t *testing.T) {
	res, ok := TrivyResourceFor("vulnerabilityreports")
	require.True(t, ok)
	ref := stream.ObjectRef{Name: "replicaset-web-app", Namespace: "shop"}
	d := ReadReportDetail(ref, res, obj(t, vulnReport))
	assert.Equal(t, Report{
		Ref: ref, Type: Vulnerabilities, WorkloadKind: "ReplicaSet", WorkloadName: "web-7d9", Container: "app",
		Image:  "index.docker.io/library/nginx:1.25",
		Counts: Counts{Critical: 1, High: 2, Low: 1, Unknown: 3},
	}, d.Report)
	require.Len(t, d.Items, 2)
	assert.Equal(t, ReportItem{ID: "CVE-1", Severity: Critical, Title: "Overflow", Package: "openssl", Installed: "3.0", Fixed: "3.1", Link: "https://avd.example/CVE-1"}, d.Items[0])
	assert.Equal(t, "CVE-2", d.Items[1].ID)
}

func TestReadReportWithoutLabelsAndByDigest(t *testing.T) {
	u := obj(t, `
apiVersion: aquasecurity.github.io/v1alpha1
kind: ConfigAuditReport
metadata:
  name: r
  ownerReferences: [{apiVersion: apps/v1, kind: StatefulSet, name: db, uid: u, controller: true}]
report:
  artifact: {repository: repo, digest: "sha256:abc"}
  checks:
  - {checkID: KSV001, severity: HIGH, title: Root, messages: [a, b], success: false}
  - {checkID: KSV002, severity: LOW, success: true}
`)
	res, _ := TrivyResourceFor("configauditreports")
	d := ReadReportDetail(stream.ObjectRef{}, res, u)
	assert.Equal(t, "StatefulSet", d.WorkloadKind)
	assert.Equal(t, "db", d.WorkloadName)
	assert.Equal(t, "repo@sha256:abc", d.Image)
	require.Len(t, d.Items, 1, "passed checks are not findings")
	assert.Equal(t, "a; b", d.Items[0].Detail)
}

// A leaked secret's match never reaches the UI.
func TestExposedSecretMatchIsDropped(t *testing.T) {
	u := obj(t, `
apiVersion: aquasecurity.github.io/v1alpha1
kind: ExposedSecretReport
metadata: {name: r}
report:
  secrets:
  - {ruleID: aws-access-key-id, severity: CRITICAL, title: AWS key, category: AWS, target: /app/.env, match: "KEY=AKIAIOSFODNN7EXAMPLE"}
`)
	res, _ := TrivyResourceFor("exposedsecretreports")
	d := ReadReportDetail(stream.ObjectRef{}, res, u)
	require.Len(t, d.Items, 1)
	assert.Equal(t, "/app/.env", d.Items[0].Target)
	assert.NotContains(t, fmt.Sprintf("%+v", d), "AKIA")
}

func TestReportItemsAreBounded(t *testing.T) {
	var b strings.Builder
	b.WriteString("apiVersion: v1\nkind: R\nmetadata: {name: r}\nreport:\n  checks:\n")
	for i := range maxReportItems + 3 {
		fmt.Fprintf(&b, "  - {checkID: C%d, severity: LOW}\n", i)
	}
	res, _ := TrivyResourceFor("rbacassessmentreports")
	d := ReadReportDetail(stream.ObjectRef{}, res, obj(t, b.String()))
	assert.Len(t, d.Items, maxReportItems)
	assert.Equal(t, 3, d.Truncated)
	_, ok := TrivyResourceFor("secrets")
	assert.False(t, ok)
}
