package core

// GitOps (spec §6.8): Argo CD and Flux actions, done through the Kubernetes
// API as the argocd and flux CLIs do, and the list of drifted objects. The
// tables themselves use the ordinary row machinery (internal/resources).

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

const (
	argoRefreshAnnotation = "argocd.argoproj.io/refresh"
	fluxRequestAnnotation = "reconcile.fluxcd.io/requestedAt"

	argoBusyMessage      = "another operation is already in progress"
	argoDeletingMessage  = "the application is being deleted"
	argoAutoSyncMessage  = "auto-sync is on, so only the target revision can be synced"
	argoMultiSrcMessage  = "a revision cannot be set on an application with several sources"
	fluxSuspendedMessage = "resume it before reconciling"
	fluxResetMessage     = "only a HelmRelease has retries to reset"

	fluxResetAnnotation = "reconcile.fluxcd.io/resetAt"
)

// ArgoSyncOptions tunes ArgoSync. An empty Revision syncs to the target
// revision. On a production cluster a sync that prunes (and is not a dry run)
// needs Confirm to equal the Application's name.
type ArgoSyncOptions struct {
	Revision string `json:"revision"`
	Prune    bool   `json:"prune"`
	DryRun   bool   `json:"dryRun"`
	Confirm  string `json:"confirm"`
}

// ArgoSync requests a sync of an Argo CD Application by setting its
// operation, as `argocd app sync` does. It is refused while another operation
// is requested.
func (c *Core) ArgoSync(ctx context.Context, ref stream.ObjectRef, opts ArgoSyncOptions) (err error) {
	defer func() {
		c.recordAction("argocd-sync", ref,
			fmt.Sprintf("prune=%t dryRun=%t revision=%s", opts.Prune, opts.DryRun, clip(opts.Revision, maxDetailLen)), err)
	}()
	conn, err := c.writeConn(ctx, ref.Cluster)
	if err != nil {
		return err
	}
	if err := requireResource(ref, resources.ArgoGroup, "applications"); err != nil {
		return err
	}
	if opts.Prune && !opts.DryRun && c.tags(ref.Cluster).Production && opts.Confirm != ref.Name {
		return apierr.New(apierr.Invalid, confirmNameMessage)
	}
	r := resourceFor(conn.Dynamic, ref)
	// The patch carries the resourceVersion that was checked, so an operation
	// started meanwhile is never overwritten; the controller's status writes
	// only cost a retry.
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		app, err := r.Get(ctx, ref.Name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		patch, err := syncPatch(app, opts, c.user)
		if err != nil {
			return err
		}
		_, err = r.Patch(ctx, ref.Name, types.MergePatchType, patch, metav1.PatchOptions{})
		return err
	})
	if err != nil {
		return c.apiError(ref.Cluster, conn, err)
	}
	return nil
}

// syncPatch is the merge patch that requests opts on app, or why it cannot be
// requested. Sync options and the retry policy come from the Application's
// sync policy, as Argo CD's API server takes them.
//
// Like that server it also clears status.operationState (the CRD has no status
// subresource). The controller merge-patches its new state over the old one
// and resumes from the result, so a previous prune, dryRun, resources list or
// retry count would otherwise apply to this sync.
func syncPatch(app *unstructured.Unstructured, opts ArgoSyncOptions, user string) ([]byte, error) {
	if app.GetDeletionTimestamp() != nil {
		return nil, apierr.New(apierr.Conflict, argoDeletingMessage)
	}
	// Only a set operation is run by the controller; a phase left behind
	// after one was removed by hand must not block syncs for good.
	if _, requested := app.Object["operation"].(map[string]any); requested {
		return nil, apierr.New(apierr.Conflict, argoBusyMessage)
	}
	policy, _, _ := unstructured.NestedMap(app.Object, "spec", "syncPolicy")
	sync := map[string]any{}
	if opts.Revision != "" {
		if sources, _, _ := unstructured.NestedSlice(app.Object, "spec", "sources"); len(sources) > 0 {
			return nil, apierr.New(apierr.Invalid, argoMultiSrcMessage)
		}
		target, _, _ := unstructured.NestedString(app.Object, "spec", "source", "targetRevision")
		if automated, ok := policy["automated"].(map[string]any); ok && automated["enabled"] != false &&
			!opts.DryRun && opts.Revision != cmp.Or(target, "HEAD") {
			return nil, apierr.New(apierr.Invalid, argoAutoSyncMessage)
		}
		sync["revision"] = opts.Revision
	}
	if opts.Prune {
		sync["prune"] = true
	}
	if opts.DryRun {
		sync["dryRun"] = true
	}
	if o, ok := policy["syncOptions"]; ok {
		sync["syncOptions"] = o
	}
	operation := map[string]any{"sync": sync, "initiatedBy": map[string]any{"username": user}}
	if o, ok := policy["retry"]; ok {
		operation["retry"] = o
	}
	b, err := json.Marshal(map[string]any{
		"metadata":  map[string]any{"resourceVersion": app.GetResourceVersion()},
		"operation": operation,
		"status":    map[string]any{"operationState": nil},
	})
	if err != nil {
		return nil, apierr.New(apierr.Internal, "encode patch: %v", err)
	}
	return b, nil
}

// ArgoRefresh asks Argo CD to compare an Application with Git again; hard
// also drops its cached manifests.
func (c *Core) ArgoRefresh(ctx context.Context, ref stream.ObjectRef, hard bool) (err error) {
	defer func() { c.recordAction("argocd-refresh", ref, fmt.Sprintf("hard=%t", hard), err) }()
	conn, err := c.writeConn(ctx, ref.Cluster)
	if err != nil {
		return err
	}
	if err := requireResource(ref, resources.ArgoGroup, "applications"); err != nil {
		return err
	}
	kind := "normal"
	if hard {
		kind = "hard"
	}
	return c.mergePatch(ctx, conn, ref, annotationPatch(argoRefreshAnnotation, kind))
}

func annotationPatch(key, value string) map[string]any {
	return map[string]any{"metadata": map[string]any{"annotations": map[string]any{key: value}}}
}

// requireFlux refuses a ref that does not name one Flux object.
func requireFlux(ref stream.ObjectRef) error {
	return requireResource(ref, ref.GVR.Group, resources.FluxResources[ref.GVR.Group]...)
}

// FluxReconcile asks Flux to reconcile an object now, as `flux reconcile`
// does. A suspended object is refused, since its controller would ignore it.
// reset, for a HelmRelease only, also clears its failure counts so that one
// out of retries is tried again, as `flux reconcile hr --reset` does.
func (c *Core) FluxReconcile(ctx context.Context, ref stream.ObjectRef, reset bool) (err error) {
	defer func() { c.recordAction("flux-reconcile", ref, fmt.Sprintf("reset=%t", reset), err) }()
	conn, err := c.writeConn(ctx, ref.Cluster)
	if err != nil {
		return err
	}
	if err := requireFlux(ref); err != nil {
		return err
	}
	if reset && ref.GVR.Group != resources.FluxHelmGroup {
		return apierr.New(apierr.Invalid, fluxResetMessage)
	}
	u, err := resourceFor(conn.Dynamic, ref).Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		return c.apiError(ref.Cluster, conn, err)
	}
	if resources.FluxStateOf(u).Suspended {
		return apierr.New(apierr.Invalid, fluxSuspendedMessage)
	}
	now := time.Now().Format(time.RFC3339Nano)
	annotations := map[string]any{fluxRequestAnnotation: now}
	if reset {
		// helm-controller resets only when resetAt equals requestedAt.
		annotations[fluxResetAnnotation] = now
	}
	return c.mergePatch(ctx, conn, ref, map[string]any{"metadata": map[string]any{"annotations": annotations}})
}

// FluxSuspend suspends or resumes a Flux object's reconciliation.
func (c *Core) FluxSuspend(ctx context.Context, ref stream.ObjectRef, suspend bool) (err error) {
	defer func() { c.recordAction("flux-suspend", ref, fmt.Sprintf("suspend=%t", suspend), err) }()
	conn, err := c.writeConn(ctx, ref.Cluster)
	if err != nil {
		return err
	}
	if err := requireFlux(ref); err != nil {
		return err
	}
	return c.mergePatch(ctx, conn, ref, map[string]any{"spec": map[string]any{"suspend": suspend}})
}

// GitOpsDrift lists the Argo CD Applications that are out of sync, degraded,
// missing or cannot be compared and the Flux objects that are stalled or not ready.
type GitOpsDrift struct {
	Items []DriftItem `json:"items"`
	// Errors names the kinds that could not be listed and why.
	Errors []string `json:"errors"`
}

// DriftItem is one drifted object. The Argo fields are empty for Flux objects
// and the other way round.
type DriftItem struct {
	Ref     stream.ObjectRef `json:"ref"`
	Kind    string           `json:"kind"`
	Message string           `json:"message"`

	Sync        string          `json:"sync"`
	Health      string          `json:"health"`
	Destination ArgoDestination `json:"destination"`
	Resources   []DriftResource `json:"resources"`

	Ready     string `json:"ready"`
	Stalled   bool   `json:"stalled"`
	Suspended bool   `json:"suspended"`
}

// ArgoDestination is where an Application deploys to.
type ArgoDestination struct {
	Server    string `json:"server"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

// DriftResource is an out-of-sync, degraded or missing resource of an
// Application.
type DriftResource struct {
	Group     string `json:"group"`
	Version   string `json:"version"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Sync      string `json:"sync"`
	Health    string `json:"health"`
	Message   string `json:"message"`
}

// GitOpsDrift reads the drift list. It only reads, so read-only clusters
// allow it.
func (c *Core) GitOpsDrift(ctx context.Context, clusterID string) (GitOpsDrift, error) {
	out := GitOpsDrift{Items: []DriftItem{}, Errors: []string{}}
	conn, err := c.conn(ctx, clusterID)
	if err != nil {
		return out, err
	}
	ts, err := c.typesFor(ctx, clusterID)
	if err != nil {
		return out, err
	}
	for _, rt := range ts.types {
		argo := rt.GVR.Group == resources.ArgoGroup && rt.GVR.Resource == "applications"
		if !argo && !slices.Contains(resources.FluxResources[rt.GVR.Group], rt.GVR.Resource) {
			continue
		}
		if err := c.driftOf(ctx, clusterID, conn, rt, &out); err != nil {
			// One broken kind must not hide the others, but a lost cluster or
			// an abandoned call ends the read.
			if err.Code == apierr.AuthExpired || err.Code == apierr.Unreachable || ctx.Err() != nil {
				return out, err
			}
			out.Errors = append(out.Errors, rt.Kind+": "+err.Message)
		}
	}
	slices.SortFunc(out.Items, func(a, b DriftItem) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Ref.Namespace, b.Ref.Namespace), cmp.Compare(a.Ref.Name, b.Ref.Name))
	})
	return out, nil
}

// driftOf appends the drifted objects of rt to out.
func (c *Core) driftOf(ctx context.Context, id string, conn *cluster.Conn, rt resources.ResourceType, out *GitOpsDrift) *apierr.Error {
	list, err := conn.Dynamic.Resource(rt.GVR.ToSchema()).List(ctx, metav1.ListOptions{})
	if err != nil {
		return c.apiError(id, conn, err)
	}
	for i := range list.Items {
		u := &list.Items[i]
		var item DriftItem
		var drifted bool
		if rt.GVR.Group == resources.ArgoGroup {
			item, drifted = argoDrift(u)
		} else {
			item, drifted = fluxDrift(u)
		}
		if drifted {
			item.Ref = stream.ObjectRef{Cluster: id, GVR: rt.GVR, Namespace: u.GetNamespace(), Name: u.GetName()}
			item.Kind = rt.Kind
			out.Items = append(out.Items, item)
		}
	}
	return nil
}

func unhealthy(health string) bool { return health == "Degraded" || health == "Missing" }

func argoDrift(u *unstructured.Unstructured) (DriftItem, bool) {
	item := DriftItem{Message: resources.ArgoMessage(u), Resources: []DriftResource{}}
	item.Sync, _, _ = unstructured.NestedString(u.Object, "status", "sync", "status")
	item.Health, _, _ = unstructured.NestedString(u.Object, "status", "health", "status")
	drifted := item.Sync == "OutOfSync" || unhealthy(item.Health)
	// Sync Unknown with a failed comparison is not evidence of being in sync.
	if item.Sync == "Unknown" {
		if m, failed := resources.ArgoComparisonError(u); failed {
			item.Message, drifted = m, true
		}
	}
	if !drifted {
		return item, false
	}
	d := &item.Destination
	d.Server, _, _ = unstructured.NestedString(u.Object, "spec", "destination", "server")
	d.Name, _, _ = unstructured.NestedString(u.Object, "spec", "destination", "name")
	d.Namespace, _, _ = unstructured.NestedString(u.Object, "spec", "destination", "namespace")
	managed, _, _ := unstructured.NestedSlice(u.Object, "status", "resources")
	for _, raw := range managed {
		m, _ := raw.(map[string]any)
		s := func(path ...string) string { v, _, _ := unstructured.NestedString(m, path...); return v }
		r := DriftResource{
			Group: s("group"), Version: s("version"), Kind: s("kind"), Namespace: s("namespace"), Name: s("name"),
			Sync: s("status"), Health: s("health", "status"), Message: s("health", "message"),
		}
		if r.Sync == "OutOfSync" || unhealthy(r.Health) {
			item.Resources = append(item.Resources, r)
		}
	}
	return item, true
}

func fluxDrift(u *unstructured.Unstructured) (DriftItem, bool) {
	s := resources.FluxStateOf(u)
	item := DriftItem{
		Message: s.Message, Resources: []DriftResource{},
		Ready: s.Ready, Stalled: s.Stalled, Suspended: s.Suspended,
	}
	// No Ready condition: nothing reconciles it (an OCI HelmRepository).
	return item, s.Stalled || (s.Ready != "" && s.Ready != "True")
}
