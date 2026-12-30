package resources

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"
)

func gitopsObject(t *testing.T, manifest string) *unstructured.Unstructured {
	t.Helper()
	u := &unstructured.Unstructured{}
	require.NoError(t, yaml.Unmarshal([]byte(manifest), &u.Object))
	return u
}

// gitopsCells renders u through its columns, by header name. The CRD's own printer
// columns must not replace Spar's.
func gitopsCells(u *unstructured.Unstructured) map[string]string {
	gvk := u.GroupVersionKind()
	crd := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"versions": []any{
		map[string]any{"name": gvk.Version, "additionalPrinterColumns": []any{
			map[string]any{"name": "Upstream", "type": "string", "jsonPath": ".metadata.name"},
		}},
	}}}}
	out := map[string]string{}
	for _, d := range ColumnsFor(schema.GroupKind{Group: gvk.Group, Kind: gvk.Kind}, gvk.Version, crd) {
		out[d.Header.Name] = d.Value(u)
	}
	return out
}

const sha = "0123456789abcdef0123456789abcdef01234567"

func TestGitOpsColumnsAndStatus(t *testing.T) {
	for _, tt := range []struct {
		name, manifest, status string
		want                   map[string]string
	}{
		{
			name: "application with several sources, syncing",
			manifest: `
apiVersion: argoproj.io/v1alpha1
kind: Application
spec: {destination: {name: staging, namespace: web}}
operation: {sync: {}}
status:
  sync: {status: Synced, revisions: ["` + sha + `", "1.2.3"]}
  health: {status: Healthy}
  operationState: {phase: Succeeded, finishedAt: "2026-01-02T03:04:05Z"}
`,
			status: StatusPending,
			want: map[string]string{
				"Sync": "Synced", "Health": "Healthy", "Revision": "0123456789ab,1.2.3", "Target": "staging/web",
				"Last Sync": "2026-01-02T03:04:05Z", "Operation": "Pending",
			},
		},
		{
			name: "application out of sync on another server",
			manifest: `
apiVersion: argoproj.io/v1alpha1
kind: Application
spec: {destination: {server: "https://other:6443"}}
status: {sync: {status: OutOfSync}, health: {status: Healthy}, operationState: {phase: Running}}
`,
			status: StatusWarn,
			want: map[string]string{
				"Sync": "OutOfSync", "Health": "Healthy", "Revision": "", "Target": "https://other:6443/",
				"Last Sync": "", "Operation": "Running",
			},
		},
		{
			name: "applicationset with an error",
			manifest: `
apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
spec: {template: {spec: {project: team}}}
status:
  resources: [{name: a}, {name: b}]
  conditions: [{type: ErrorOccurred, status: "True", message: bad generator}]
`,
			status: StatusError,
			want:   map[string]string{"Status": "Error", "Project": "team", "Apps": "2", "Message": "bad generator"},
		},
		{
			name: "applicationset up to date",
			manifest: `
apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
status: {conditions: [{type: ResourcesUpToDate, status: "True"}]}
`,
			status: StatusOK,
			want:   map[string]string{"Status": "Up to date", "Project": "", "Apps": "0", "Message": ""},
		},
		{
			name: "kustomization ready",
			manifest: `
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
status:
  lastAppliedRevision: "main@sha1:` + sha + `"
  history:
    - {lastReconciled: "2026-03-04T00:00:00Z", lastReconciledStatus: HealthCheckFailed}
    - {lastReconciled: "2026-02-03T00:00:00Z", lastReconciledStatus: ReconciliationSucceeded}
  conditions: [{type: Ready, status: "True", message: applied, lastTransitionTime: "2026-01-02T03:04:05Z"}]
`,
			status: StatusOK,
			want: map[string]string{
				"Ready": "True", "Revision": "main@sha1:0123456789ab", "Last Applied": "2026-02-03T00:00:00Z",
				"Suspended": "", "Message": "applied",
			},
		},
		{
			name: "helmrelease v2 reconciling",
			manifest: `
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
status:
  history:
    - {chartVersion: 6.5.0, status: failed, lastDeployed: "2026-03-04T00:00:00Z"}
    - {chartVersion: 6.4.0, status: superseded, lastDeployed: "2026-02-03T00:00:00Z"}
  conditions: [{type: Ready, status: Unknown, message: installing}]
`,
			status: StatusPending,
			want: map[string]string{
				"Ready": "Unknown", "Revision": "6.5.0", "Last Applied": "2026-02-03T00:00:00Z",
				"Suspended": "", "Message": "installing",
			},
		},
		{
			name: "helmrelease v2beta2, suspended",
			manifest: `
apiVersion: helm.toolkit.fluxcd.io/v2beta2
kind: HelmRelease
spec: {suspend: true}
status:
  lastAttemptedRevision: 1.0.0
  conditions: [{type: Ready, status: "True", lastTransitionTime: "2026-01-02T03:04:05Z"}]
`,
			status: StatusWarn,
			want: map[string]string{
				"Ready": "True", "Revision": "1.0.0", "Last Applied": "2026-01-02T03:04:05Z",
				"Suspended": "Yes", "Message": "",
			},
		},
		{
			name: "a failing kustomization that never applied",
			manifest: `
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
status:
  history: [{lastReconciled: "2026-03-04T00:00:00Z", lastReconciledStatus: ReconciliationFailed}]
  conditions: [{type: Ready, status: "False", message: build failed, lastTransitionTime: "2026-01-02T03:04:05Z"}]
`,
			status: StatusError,
			want: map[string]string{
				"Ready": "False", "Revision": "", "Last Applied": "", "Suspended": "", "Message": "build failed",
			},
		},
		{
			name: "stalled git repository",
			manifest: `
apiVersion: source.toolkit.fluxcd.io/v1
kind: GitRepository
status:
  artifact: {revision: "v1.0.0@sha1:abc", lastUpdateTime: "2026-01-02T03:04:05Z"}
  conditions:
    - {type: Ready, status: "False", message: checkout failed}
    - {type: Stalled, status: "True", message: invalid URL}
`,
			status: StatusError,
			want: map[string]string{
				"Ready": "False", "Revision": "v1.0.0@sha1:abc", "Last Applied": "2026-01-02T03:04:05Z",
				"Suspended": "", "Message": "invalid URL",
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			u := gitopsObject(t, tt.manifest)
			assert.Equal(t, tt.want, gitopsCells(u))
			assert.Equal(t, tt.status, Status(u))
		})
	}
}

func TestArgoMessageOrder(t *testing.T) {
	u := gitopsObject(t, `
status:
  conditions: [{message: comparison failed}]
  health: {message: degraded}
  operationState: {phase: Failed, message: sync failed}
`)
	assert.Equal(t, "comparison failed", ArgoMessage(u))
	unstructured.RemoveNestedField(u.Object, "status", "conditions")
	assert.Equal(t, "degraded", ArgoMessage(u))
	unstructured.RemoveNestedField(u.Object, "status", "health")
	assert.Equal(t, "sync failed", ArgoMessage(u))
	require.NoError(t, unstructured.SetNestedField(u.Object, "Succeeded", "status", "operationState", "phase"))
	assert.Empty(t, ArgoMessage(u))
}
