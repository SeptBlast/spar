//go:build envtest

package envtest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	apiextclient "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/core"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

var (
	applicationsGVR    = resources.GVR{Group: "argoproj.io", Version: "v1alpha1", Resource: "applications"}
	kustomizationsGVR  = resources.GVR{Group: "kustomize.toolkit.fluxcd.io", Version: "v1", Resource: "kustomizations"}
	helmReleasesGVR    = resources.GVR{Group: "helm.toolkit.fluxcd.io", Version: "v2", Resource: "helmreleases"}
	helmRepositoryGVR  = resources.GVR{Group: "source.toolkit.fluxcd.io", Version: "v1", Resource: "helmrepositories"}
	ociRepositoriesGVR = resources.GVR{Group: "source.toolkit.fluxcd.io", Version: "v1beta2", Resource: "ocirepositories"}
)

// installGitOps installs the minimal Argo CD and Flux CRDs of
// test/testdata/gitops and removes them, waiting until they are gone.
func installGitOps(t *testing.T) {
	t.Helper()
	crds, err := envtest.InstallCRDs(adminCfg, envtest.CRDInstallOptions{Paths: []string{"../testdata/gitops"}, ErrorIfPathMissing: true})
	require.NoError(t, err)
	client, err := apiextclient.NewForConfig(adminCfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx := context.Background()
		api := client.ApiextensionsV1().CustomResourceDefinitions()
		for _, c := range crds {
			require.NoError(t, api.Delete(ctx, c.Name, metav1.DeleteOptions{}))
		}
		for _, c := range crds {
			require.Eventually(t, func() bool {
				_, err := api.Get(ctx, c.Name, metav1.GetOptions{})
				return apierrors.IsNotFound(err)
			}, 30*time.Second, 50*time.Millisecond, "CRD %s not removed", c.Name)
		}
	})
}

// createObject creates the object of manifest in ns at gvr and then, when
// the manifest has a status, writes it through the status subresource if the
// CRD has one.
func createObject(t *testing.T, gvr resources.GVR, ns, manifest string) *unstructured.Unstructured {
	t.Helper()
	u := &unstructured.Unstructured{}
	require.NoError(t, yaml.Unmarshal([]byte(manifest), &u.Object))
	client, err := dynamic.NewForConfig(adminCfg)
	require.NoError(t, err)
	r := client.Resource(gvr.ToSchema()).Namespace(ns)
	status, hasStatus := u.Object["status"]
	var created *unstructured.Unstructured
	// A just-installed CRD may not be served yet.
	require.Eventually(t, func() bool {
		created, err = r.Create(context.Background(), u.DeepCopy(), metav1.CreateOptions{})
		return err == nil
	}, 30*time.Second, 100*time.Millisecond, "create %s: %v", u.GetName(), err)
	if hasStatus && gvr != applicationsGVR {
		created.Object["status"] = status
		created, err = r.UpdateStatus(context.Background(), created, metav1.UpdateOptions{})
		require.NoError(t, err)
	}
	return created
}

func getObject(t *testing.T, gvr resources.GVR, ns, name string) *unstructured.Unstructured {
	t.Helper()
	client, err := dynamic.NewForConfig(adminCfg)
	require.NoError(t, err)
	u, err := client.Resource(gvr.ToSchema()).Namespace(ns).Get(context.Background(), name, metav1.GetOptions{})
	require.NoError(t, err)
	return u
}

// patches records every PATCH the backend sends.
type patches struct {
	mu   sync.Mutex
	sent []sentPatch
	// before, when set, runs once, before the next PATCH reaches the server.
	before func()
}

type sentPatch struct {
	path, contentType, body string
}

func (p *patches) wrap(next http.RoundTripper) http.RoundTripper {
	return roundTripper(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPatch {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			p.mu.Lock()
			p.sent = append(p.sent, sentPatch{r.URL.Path, r.Header.Get("Content-Type"), string(body)})
			before := p.before
			p.before = nil
			p.mu.Unlock()
			if before != nil {
				before()
			}
		}
		return next.RoundTrip(r)
	})
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// take returns the patches sent since the last call.
func (p *patches) take() []sentPatch {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.sent
	p.sent = nil
	return out
}

// only asserts that exactly one merge patch was sent, to path, with body.
func (p *patches) only(t *testing.T, path, body string) {
	t.Helper()
	got := p.take()
	require.Len(t, got, 1)
	assert.Equal(t, path, got[0].path)
	assert.Equal(t, "application/merge-patch+json", got[0].contentType)
	assert.JSONEq(t, body, got[0].body)
}

func objectPath(gvr resources.GVR, ns, name string) string {
	return "/apis/" + gvr.Group + "/" + gvr.Version + "/namespaces/" + ns + "/" + gvr.Resource + "/" + name
}

const appManifest = `
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: web
spec:
  project: default
  source: {repoURL: https://git.example/repo, path: web, targetRevision: main}
  destination: {server: https://kubernetes.default.svc, namespace: prod}
  syncPolicy:
    syncOptions: [CreateNamespace=true]
    retry: {limit: 2}
status:
  sync: {status: OutOfSync, revision: "0123456789012345678901234567890123456789"}
  health: {status: Degraded, message: deployment web is degraded}
  resources:
    - {group: apps, version: v1, kind: Deployment, namespace: prod, name: web, status: OutOfSync, health: {status: Degraded}}
    - {version: v1, kind: Service, namespace: prod, name: web, status: Synced, health: {status: Healthy}}
`

func TestEnvtestGitOpsViewsFollowCRDs(t *testing.T) {
	ctx := context.Background()
	b := adminBackend(t, backendOpts{})
	served := func() map[resources.GVR]bool {
		types, err := b.core.ListResourceTypes(ctx, b.id)
		require.NoError(t, err)
		out := map[resources.GVR]bool{}
		for _, rt := range types {
			if rt.GVR.Group == "argoproj.io" || strings.HasSuffix(rt.GVR.Group, ".toolkit.fluxcd.io") {
				out[rt.GVR] = true
			}
		}
		return out
	}
	require.Empty(t, served(), "no GitOps types without the CRDs")
	drift, err := b.core.GitOpsDrift(ctx, b.id)
	require.NoError(t, err)
	assert.Empty(t, drift.Items)
	assert.Empty(t, drift.Errors)

	installGitOps(t)
	// The served versions come from discovery: OCIRepository is v1beta2 here.
	require.Eventually(t, func() bool { return len(served()) == 7 }, 30*time.Second, 100*time.Millisecond)
	got := served()
	for _, gvr := range []resources.GVR{applicationsGVR, kustomizationsGVR, helmReleasesGVR, helmRepositoryGVR, ociRepositoriesGVR} {
		assert.True(t, got[gvr], "%v not served: %v", gvr, got)
	}

	ns := createNamespace(t, "gitops-views")
	createObject(t, applicationsGVR, ns, appManifest)
	sub, err := b.core.Subscribe(ctx, stream.Query{Clusters: []string{b.id}, GVR: applicationsGVR, Namespaces: []string{ns}})
	require.NoError(t, err)
	snap, _, ok := b.ev.find(sub, stream.EventSnapshot, 0)
	require.True(t, ok)
	var names []string
	for _, c := range snap.Columns.([]resources.ColumnHeader) {
		names = append(names, c.Name)
	}
	assert.Equal(t, []string{"Name", "Namespace", "Sync", "Health", "Revision", "Target", "Last Sync", "Operation"}, names)
	rows := rowsOf(t, snap.Rows)
	require.Len(t, rows, 1)
	assert.Equal(t, []string{"OutOfSync", "Degraded", "012345678901", "in-cluster/prod", "", ""}, rows[0].Cells)
	assert.Equal(t, "error", rows[0].Status)
}

func TestEnvtestGitOpsActions(t *testing.T) {
	ctx := context.Background()
	installGitOps(t)
	ns := createNamespace(t, "gitops-actions")
	sent := &patches{}
	log := &auditLog{}
	b := adminBackend(t, backendOpts{wrap: sent.wrap, audit: log, tags: config.ClusterTags{Production: true}})
	app := stream.ObjectRef{Cluster: b.id, GVR: applicationsGVR, Namespace: ns, Name: "web"}
	ks := stream.ObjectRef{Cluster: b.id, GVR: kustomizationsGVR, Namespace: ns, Name: "apps"}
	createObject(t, applicationsGVR, ns, appManifest)
	createObject(t, kustomizationsGVR, ns, `
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata: {name: apps}
spec: {path: ./apps, prune: true}
`)
	appPath, ksPath := objectPath(applicationsGVR, ns, "web"), objectPath(kustomizationsGVR, ns, "apps")
	user := audit.CurrentUser()

	// A pruning sync on production needs the name; nothing is sent without it.
	err := b.core.ArgoSync(ctx, app, core.ArgoSyncOptions{Prune: true, Confirm: "we"})
	require.Equal(t, apierr.Invalid, codeOf(t, err))
	require.Empty(t, sent.take())

	// A dry run prunes nothing and needs no token.
	rv := getObject(t, applicationsGVR, ns, "web").GetResourceVersion()
	require.NoError(t, b.core.ArgoSync(ctx, app, core.ArgoSyncOptions{Prune: true, DryRun: true}))
	sent.only(t, appPath, `{"metadata":{"resourceVersion":"`+rv+`"},"operation":{"initiatedBy":{"username":"`+user+`"},`+
		`"retry":{"limit":2},"sync":{"dryRun":true,"prune":true,"syncOptions":["CreateNamespace=true"]}},"status":{"operationState":null}}`)

	// The requested operation has not been picked up yet: a second sync is refused.
	err = b.core.ArgoSync(ctx, app, core.ArgoSyncOptions{})
	require.Equal(t, apierr.Conflict, codeOf(t, err))
	require.Empty(t, sent.take())

	// The controller runs it (the operation stays set): still refused.
	client, err := dynamic.NewForConfig(adminCfg)
	require.NoError(t, err)
	running := getObject(t, applicationsGVR, ns, "web")
	require.NoError(t, unstructured.SetNestedField(running.Object, "Running", "status", "operationState", "phase"))
	running, err = client.Resource(applicationsGVR.ToSchema()).Namespace(ns).Update(ctx, running, metav1.UpdateOptions{})
	require.NoError(t, err)
	err = b.core.ArgoSync(ctx, app, core.ArgoSyncOptions{})
	require.Equal(t, apierr.Conflict, codeOf(t, err))
	require.Empty(t, sent.take())

	// Finished: a confirmed prune to a revision goes through.
	delete(running.Object, "operation")
	require.NoError(t, unstructured.SetNestedField(running.Object, "Succeeded", "status", "operationState", "phase"))
	running, err = client.Resource(applicationsGVR.ToSchema()).Namespace(ns).Update(ctx, running, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.NoError(t, b.core.ArgoSync(ctx, app, core.ArgoSyncOptions{Revision: "v2", Prune: true, Confirm: "web"}))
	sent.only(t, appPath, `{"metadata":{"resourceVersion":"`+running.GetResourceVersion()+`"},"operation":{"initiatedBy":{"username":"`+user+`"},`+
		`"retry":{"limit":2},"sync":{"prune":true,"revision":"v2","syncOptions":["CreateNamespace=true"]}},"status":{"operationState":null}}`)
	op, _, err := unstructured.NestedString(getObject(t, applicationsGVR, ns, "web").Object, "operation", "sync", "revision")
	require.NoError(t, err)
	assert.Equal(t, "v2", op)

	require.NoError(t, b.core.ArgoRefresh(ctx, app, false))
	sent.only(t, appPath, `{"metadata":{"annotations":{"argocd.argoproj.io/refresh":"normal"}}}`)
	require.NoError(t, b.core.ArgoRefresh(ctx, app, true))
	sent.only(t, appPath, `{"metadata":{"annotations":{"argocd.argoproj.io/refresh":"hard"}}}`)

	before := time.Now()
	require.NoError(t, b.core.FluxReconcile(ctx, ks, false))
	at := getObject(t, kustomizationsGVR, ns, "apps").GetAnnotations()["reconcile.fluxcd.io/requestedAt"]
	stamp, err := time.Parse(time.RFC3339Nano, at)
	require.NoError(t, err)
	assert.False(t, stamp.Before(before.Truncate(time.Second)))
	sent.only(t, ksPath, `{"metadata":{"annotations":{"reconcile.fluxcd.io/requestedAt":"`+at+`"}}}`)

	require.NoError(t, b.core.FluxSuspend(ctx, ks, true))
	sent.only(t, ksPath, `{"spec":{"suspend":true}}`)
	err = b.core.FluxReconcile(ctx, ks, false)
	require.Equal(t, apierr.Invalid, codeOf(t, err), "a suspended object is not reconciled")
	require.Empty(t, sent.take())
	require.NoError(t, b.core.FluxSuspend(ctx, ks, false))
	sent.only(t, ksPath, `{"spec":{"suspend":false}}`)

	// The actions refuse other resources.
	err = b.core.FluxSuspend(ctx, app, true)
	require.Equal(t, apierr.Invalid, codeOf(t, err))
	err = b.core.ArgoRefresh(ctx, ks, false)
	require.Equal(t, apierr.Invalid, codeOf(t, err))
	require.Empty(t, sent.take())

	entries := strings.Split(log.text(), "\n")
	for _, want := range []string{
		"argocd-sync error prune=true dryRun=false revision=",
		"argocd-sync ok prune=true dryRun=true revision=",
		"argocd-sync error prune=false dryRun=false revision=",
		"argocd-sync ok prune=true dryRun=false revision=v2",
		"argocd-refresh ok hard=false",
		"argocd-refresh ok hard=true",
		"flux-reconcile ok reset=false",
		"flux-reconcile error reset=false",
		"flux-suspend ok suspend=true",
		"flux-suspend ok suspend=false",
		"flux-suspend error suspend=true",
	} {
		assert.True(t, slices.Contains(entries, want), "no audit entry %q in %q", want, entries)
	}
}

func TestEnvtestGitOpsReadOnly(t *testing.T) {
	ctx := context.Background()
	installGitOps(t)
	ns := createNamespace(t, "gitops-ro")
	createObject(t, applicationsGVR, ns, appManifest)
	sent := &patches{}
	log := &auditLog{}
	b := adminBackend(t, backendOpts{wrap: sent.wrap, audit: log, tags: config.ClusterTags{ReadOnly: true}})
	app := stream.ObjectRef{Cluster: b.id, GVR: applicationsGVR, Namespace: ns, Name: "web"}
	ks := stream.ObjectRef{Cluster: b.id, GVR: kustomizationsGVR, Namespace: ns, Name: "apps"}

	for name, err := range map[string]error{
		"argocd-sync":    b.core.ArgoSync(ctx, app, core.ArgoSyncOptions{}),
		"argocd-refresh": b.core.ArgoRefresh(ctx, app, true),
		"flux-reconcile": b.core.FluxReconcile(ctx, ks, false),
		"flux-suspend":   b.core.FluxSuspend(ctx, ks, true),
	} {
		assert.Equal(t, apierr.Forbidden, codeOf(t, err), name)
		assert.Contains(t, log.text(), name+" error", "a refusal is audited")
	}
	assert.Empty(t, sent.take())

	// Reading is allowed.
	require.Eventually(t, func() bool {
		drift, err := b.core.GitOpsDrift(ctx, b.id)
		require.NoError(t, err)
		return slices.ContainsFunc(drift.Items, func(i core.DriftItem) bool { return i.Ref == app })
	}, 30*time.Second, 100*time.Millisecond)
}

func TestEnvtestGitOpsDrift(t *testing.T) {
	ctx := context.Background()
	installGitOps(t)
	ns := createNamespace(t, "gitops-drift")
	createObject(t, applicationsGVR, ns, appManifest)
	createObject(t, applicationsGVR, ns, `
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata: {name: fine}
status: {sync: {status: Synced}, health: {status: Healthy}}
`)
	createObject(t, applicationsGVR, ns, `
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata: {name: nocompare}
status:
  sync: {status: Unknown}
  health: {status: Healthy}
  conditions:
    - {type: OrphanedResourceWarning, message: orphans}
    - {type: ComparisonError, message: repository not accessible}
`)
	// Unknown without a failed comparison: not compared yet.
	createObject(t, applicationsGVR, ns, `
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata: {name: pending}
status: {sync: {status: Unknown}}
`)
	createObject(t, kustomizationsGVR, ns, `
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata: {name: broken}
status:
  conditions:
    - {type: Ready, status: "False", reason: BuildFailed, message: kustomize build failed, lastTransitionTime: "2026-01-02T03:04:05Z"}
`)
	createObject(t, helmReleasesGVR, ns, `
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata: {name: stalled}
spec: {suspend: true}
status:
  conditions:
    - {type: Ready, status: "False", reason: InstallFailed, message: install failed, lastTransitionTime: "2026-01-02T03:04:05Z"}
    - {type: Stalled, status: "True", reason: RetriesExceeded, message: retries exhausted, lastTransitionTime: "2026-01-02T03:04:05Z"}
`)
	createObject(t, ociRepositoriesGVR, ns, `
apiVersion: source.toolkit.fluxcd.io/v1beta2
kind: OCIRepository
metadata: {name: ready}
status:
  conditions:
    - {type: Ready, status: "True", reason: Succeeded, message: stored artifact, lastTransitionTime: "2026-01-02T03:04:05Z"}
`)
	// An OCI HelmRepository has no status: nothing reconciles it.
	createObject(t, helmRepositoryGVR, ns, `
apiVersion: source.toolkit.fluxcd.io/v1
kind: HelmRepository
metadata: {name: oci}
spec: {type: oci, url: "oci://registry.example/charts"}
`)
	b := adminBackend(t, backendOpts{})

	var mine []core.DriftItem
	require.Eventually(t, func() bool {
		drift, err := b.core.GitOpsDrift(ctx, b.id)
		require.NoError(t, err)
		assert.Empty(t, drift.Errors)
		mine = slices.DeleteFunc(drift.Items, func(i core.DriftItem) bool { return i.Ref.Namespace != ns })
		return len(mine) == 4
	}, 30*time.Second, 100*time.Millisecond)

	out, err := json.Marshal(mine)
	require.NoError(t, err)
	ref := func(gvr resources.GVR, name string) stream.ObjectRef {
		return stream.ObjectRef{Cluster: b.id, GVR: gvr, Namespace: ns, Name: name}
	}
	want, err := json.Marshal([]core.DriftItem{
		{
			Ref: ref(applicationsGVR, "nocompare"), Kind: "Application", Message: "repository not accessible",
			Sync: "Unknown", Health: "Healthy", Resources: []core.DriftResource{},
		},
		{
			Ref: ref(applicationsGVR, "web"), Kind: "Application", Message: "deployment web is degraded",
			Sync: "OutOfSync", Health: "Degraded",
			Destination: core.ArgoDestination{Server: "https://kubernetes.default.svc", Namespace: "prod"},
			Resources: []core.DriftResource{
				{Group: "apps", Version: "v1", Kind: "Deployment", Namespace: "prod", Name: "web", Sync: "OutOfSync", Health: "Degraded"},
			},
		},
		{
			Ref: ref(helmReleasesGVR, "stalled"), Kind: "HelmRelease", Message: "retries exhausted",
			Resources: []core.DriftResource{}, Ready: "False", Stalled: true, Suspended: true,
		},
		{
			Ref: ref(kustomizationsGVR, "broken"), Kind: "Kustomization", Message: "kustomize build failed",
			Resources: []core.DriftResource{}, Ready: "False",
		},
	})
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(out))
}

// Kinds the user may not list are reported, not silently left out.
func TestEnvtestGitOpsDriftReportsForbiddenKinds(t *testing.T) {
	ctx := context.Background()
	installGitOps(t)
	ns := createNamespace(t, "gitops-rbac")
	createObject(t, applicationsGVR, ns, appManifest)
	const name = "argo-reader"
	_, err := adminKube.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Rules:      []rbacv1.PolicyRule{{APIGroups: []string{"argoproj.io"}, Resources: []string{"applications"}, Verbs: []string{"list"}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = adminKube.RbacV1().ClusterRoles().Delete(context.Background(), name, metav1.DeleteOptions{})
	})
	_, err = adminKube.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: name},
		Subjects:   []rbacv1.Subject{{APIGroup: "rbac.authorization.k8s.io", Kind: "User", Name: name}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = adminKube.RbacV1().ClusterRoleBindings().Delete(context.Background(), name, metav1.DeleteOptions{})
	})
	user, err := testEnv.AddUser(envtest.User{Name: name}, nil)
	require.NoError(t, err)
	raw, err := user.KubeConfig()
	require.NoError(t, err)
	kc, err := clientcmd.Load(raw)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), name+".kubeconfig")
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	b := newBackend(t, path, kc.CurrentContext, backendOpts{})

	require.Eventually(t, func() bool {
		drift, err := b.core.GitOpsDrift(ctx, b.id)
		if err != nil || len(drift.Errors) != 5 {
			return false
		}
		return slices.ContainsFunc(drift.Errors, func(e string) bool { return strings.HasPrefix(e, "Kustomization: ") }) &&
			slices.ContainsFunc(drift.Items, func(i core.DriftItem) bool { return i.Ref.Namespace == ns })
	}, 30*time.Second, 200*time.Millisecond)
}

// A sync must not inherit anything from the operation before it: the
// controller merge-patches its new state over status.operationState.
func TestEnvtestGitOpsSyncClearsPreviousOperation(t *testing.T) {
	ctx := context.Background()
	installGitOps(t)
	ns := createNamespace(t, "gitops-stale")
	createObject(t, applicationsGVR, ns, `
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata: {name: web}
status:
  operationState:
    phase: Succeeded
    retryCount: 5
    finishedAt: "2026-01-02T03:04:05Z"
    operation:
      sync: {prune: true, dryRun: true, revision: v1, resources: [{kind: Service, name: x}]}
`)
	b := adminBackend(t, backendOpts{tags: config.ClusterTags{Production: true}})
	app := stream.ObjectRef{Cluster: b.id, GVR: applicationsGVR, Namespace: ns, Name: "web"}
	require.NoError(t, b.core.ArgoSync(ctx, app, core.ArgoSyncOptions{}))

	// What the controller's setOperationState sends when it starts.
	operation, _, err := unstructured.NestedMap(getObject(t, applicationsGVR, ns, "web").Object, "operation")
	require.NoError(t, err)
	patch, err := json.Marshal(map[string]any{"status": map[string]any{"operationState": map[string]any{
		"operation": operation, "phase": "Running", "startedAt": "2026-01-03T00:00:00Z", "finishedAt": nil,
	}}})
	require.NoError(t, err)
	client, err := dynamic.NewForConfig(adminCfg)
	require.NoError(t, err)
	got, err := client.Resource(applicationsGVR.ToSchema()).Namespace(ns).
		Patch(ctx, "web", types.MergePatchType, patch, metav1.PatchOptions{})
	require.NoError(t, err)

	state, _, err := unstructured.NestedMap(got.Object, "status", "operationState")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{}, state["operation"].(map[string]any)["sync"])
	assert.NotContains(t, state, "retryCount")
}

// A write between reading the Application and patching it is retried; a new
// operation is never overwritten.
func TestEnvtestGitOpsSyncWriteConflicts(t *testing.T) {
	ctx := context.Background()
	installGitOps(t)
	ns := createNamespace(t, "gitops-conflict")
	for _, name := range []string{"status", "taken"} {
		createObject(t, applicationsGVR, ns, "apiVersion: argoproj.io/v1alpha1\nkind: Application\nmetadata: {name: "+name+"}\n")
	}
	sent := &patches{}
	b := adminBackend(t, backendOpts{wrap: sent.wrap})
	client, err := dynamic.NewForConfig(adminCfg)
	require.NoError(t, err)
	r := client.Resource(applicationsGVR.ToSchema()).Namespace(ns)
	during := func(name, patch string) stream.ObjectRef {
		sent.before = func() {
			_, err := r.Patch(ctx, name, types.MergePatchType, []byte(patch), metav1.PatchOptions{})
			assert.NoError(t, err)
		}
		return stream.ObjectRef{Cluster: b.id, GVR: applicationsGVR, Namespace: ns, Name: name}
	}

	require.NoError(t, b.core.ArgoSync(ctx, during("status", `{"status":{"health":{"status":"Healthy"}}}`), core.ArgoSyncOptions{}))
	assert.Len(t, sent.take(), 2, "refused once, then retried")
	assert.Contains(t, getObject(t, applicationsGVR, ns, "status").Object, "operation")

	err = b.core.ArgoSync(ctx, during("taken", `{"operation":{"sync":{"revision":"theirs"}}}`), core.ArgoSyncOptions{Revision: "mine"})
	require.Equal(t, apierr.Conflict, codeOf(t, err))
	assert.Len(t, sent.take(), 1)
	revision, _, err := unstructured.NestedString(getObject(t, applicationsGVR, ns, "taken").Object, "operation", "sync", "revision")
	require.NoError(t, err)
	assert.Equal(t, "theirs", revision)
}

func TestEnvtestGitOpsReconcileReset(t *testing.T) {
	ctx := context.Background()
	installGitOps(t)
	ns := createNamespace(t, "gitops-reset")
	createObject(t, helmReleasesGVR, ns, "apiVersion: helm.toolkit.fluxcd.io/v2\nkind: HelmRelease\nmetadata: {name: web}\n")
	sent := &patches{}
	log := &auditLog{}
	b := adminBackend(t, backendOpts{wrap: sent.wrap, audit: log})
	hr := stream.ObjectRef{Cluster: b.id, GVR: helmReleasesGVR, Namespace: ns, Name: "web"}

	require.NoError(t, b.core.FluxReconcile(ctx, hr, true))
	annotations := getObject(t, helmReleasesGVR, ns, "web").GetAnnotations()
	at := annotations["reconcile.fluxcd.io/requestedAt"]
	require.NotEmpty(t, at)
	sent.only(t, objectPath(helmReleasesGVR, ns, "web"),
		`{"metadata":{"annotations":{"reconcile.fluxcd.io/requestedAt":"`+at+`","reconcile.fluxcd.io/resetAt":"`+at+`"}}}`)
	assert.Contains(t, log.text(), "flux-reconcile ok reset=true")

	ks := stream.ObjectRef{Cluster: b.id, GVR: kustomizationsGVR, Namespace: ns, Name: "apps"}
	require.Equal(t, apierr.Invalid, codeOf(t, b.core.FluxReconcile(ctx, ks, true)))
	require.Empty(t, sent.take())
}

// A kind that fails to list is reported beside the others; a lost cluster,
// rejected credentials and an abandoned call end the read.
func TestEnvtestGitOpsDriftListFailures(t *testing.T) {
	ctx := context.Background()
	installGitOps(t)
	ns := createNamespace(t, "gitops-failures")
	createObject(t, applicationsGVR, ns, appManifest)
	var mu sync.Mutex
	var fail func(*http.Request) (*http.Response, error)
	b := adminBackend(t, backendOpts{wrap: func(next http.RoundTripper) http.RoundTripper {
		return roundTripper(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			f := fail
			mu.Unlock()
			if f != nil && strings.HasSuffix(r.URL.Path, "/kustomizations") {
				return f(r)
			}
			return next.RoundTrip(r)
		})
	}})
	set := func(f func(*http.Request) (*http.Response, error)) {
		mu.Lock()
		fail = f
		mu.Unlock()
	}
	status := func(code int) func(*http.Request) (*http.Response, error) {
		return func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: code, Request: r, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(fmt.Sprintf(
					`{"kind":"Status","apiVersion":"v1","status":"Failure","message":"conversion webhook down","code":%d}`, code))),
			}, nil
		}
	}

	set(status(http.StatusInternalServerError))
	require.Eventually(t, func() bool {
		drift, err := b.core.GitOpsDrift(ctx, b.id)
		require.NoError(t, err)
		return len(drift.Errors) == 1 && strings.HasPrefix(drift.Errors[0], "Kustomization: ") &&
			slices.ContainsFunc(drift.Items, func(i core.DriftItem) bool { return i.Ref.Namespace == ns })
	}, 30*time.Second, 100*time.Millisecond)

	cancelled, cancel := context.WithCancel(ctx)
	defer cancel()
	set(func(r *http.Request) (*http.Response, error) {
		cancel()
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	_, err := b.core.GitOpsDrift(cancelled, b.id)
	require.Error(t, err)

	set(func(*http.Request) (*http.Response, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	})
	_, err = b.core.GitOpsDrift(ctx, b.id)
	require.Equal(t, apierr.Unreachable, codeOf(t, err))

	set(status(http.StatusUnauthorized))
	_, err = b.core.GitOpsDrift(ctx, b.id)
	require.Equal(t, apierr.AuthExpired, codeOf(t, err))
}
