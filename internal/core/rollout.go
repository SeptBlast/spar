package core

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/stream"
)

const (
	revisionAnnotation    = "deployment.kubernetes.io/revision"
	changeCauseAnnotation = "kubernetes.io/change-cause"
)

// keptOnUndo are the Deployment annotations an undo keeps instead of taking
// them from the ReplicaSet, as kubectl does.
var keptOnUndo = []string{
	lastAppliedAnnotation,
	revisionAnnotation,
	"deployment.kubernetes.io/revision-history",
	"deployment.kubernetes.io/desired-replicas",
	"deployment.kubernetes.io/max-replicas",
	"deprecated.deployment.rollback.to",
}

// RolloutRevision is one entry of a workload's rollout history.
type RolloutRevision struct {
	Revision    int64     `json:"revision"`
	ChangeCause string    `json:"changeCause"`
	Image       []string  `json:"image"`
	CreatedAt   time.Time `json:"createdAt"`
	Current     bool      `json:"current"`
}

// revision is a RolloutRevision and what an undo to it patches.
type revision struct {
	RolloutRevision
	// patchType and patch restore this revision.
	patchType types.PatchType
	patch     []byte
}

// history is a workload's revisions, newest first.
type history struct {
	revisions []revision
	paused    bool // Deployments only
}

var rolloutResources = []string{"deployments", "statefulsets", "daemonsets"}

// Rollout restarts, pauses, resumes or undoes a rollout. toRevision is used
// by "undo" only; 0 means the previous revision.
func (c *Core) Rollout(ctx context.Context, ref stream.ObjectRef, action string, toRevision int64) (err error) {
	defer func() {
		detail := "action=" + clip(action, maxDetailLen)
		if action == "undo" {
			detail += " toRevision=" + strconv.FormatInt(toRevision, 10)
		}
		c.recordAction("rollout", ref, detail, err)
	}()
	conn, err := c.writeConn(ctx, ref.Cluster)
	if err != nil {
		return err
	}
	if err := requireResource(ref, "apps", rolloutResources...); err != nil {
		return err
	}
	deployment := ref.GVR.Resource == "deployments"
	switch action {
	case "restart":
		if deployment {
			d, err := conn.Kube.AppsV1().Deployments(ref.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
			if err != nil {
				return c.apiError(ref.Cluster, conn, err)
			}
			if d.Spec.Paused {
				return apierr.New(apierr.Invalid, "resume the rollout before restarting it")
			}
		}
		return c.mergePatch(ctx, conn, ref, map[string]any{"spec": map[string]any{"template": map[string]any{
			"metadata": map[string]any{"annotations": map[string]any{restartedAtAnnotation: time.Now().Format(time.RFC3339)}},
		}}})
	case "pause", "resume":
		if !deployment {
			return apierr.New(apierr.Invalid, "only Deployments can be paused or resumed")
		}
		return c.mergePatch(ctx, conn, ref, map[string]any{"spec": map[string]any{"paused": action == "pause"}})
	case "undo":
		h, err := rolloutHistory(ctx, conn.Kube, ref)
		if err != nil {
			return c.apiError(ref.Cluster, conn, err)
		}
		to, err := h.undoTarget(toRevision)
		if err != nil {
			return err
		}
		apps := conn.Kube.AppsV1()
		switch ref.GVR.Resource {
		case "deployments":
			_, err = apps.Deployments(ref.Namespace).Patch(ctx, ref.Name, to.patchType, to.patch, metav1.PatchOptions{})
		case "statefulsets":
			_, err = apps.StatefulSets(ref.Namespace).Patch(ctx, ref.Name, to.patchType, to.patch, metav1.PatchOptions{})
		default:
			_, err = apps.DaemonSets(ref.Namespace).Patch(ctx, ref.Name, to.patchType, to.patch, metav1.PatchOptions{})
		}
		if err != nil {
			return c.apiError(ref.Cluster, conn, err)
		}
		return nil
	default:
		return apierr.New(apierr.Invalid, "unknown rollout action %q", action)
	}
}

func (h history) undoTarget(toRevision int64) (revision, error) {
	if h.paused {
		return revision{}, apierr.New(apierr.Invalid, "resume the rollout before undoing it")
	}
	if toRevision == 0 {
		if len(h.revisions) < 2 {
			return revision{}, apierr.New(apierr.Invalid, "no previous revision to roll back to")
		}
		return h.revisions[1], nil
	}
	for _, r := range h.revisions {
		if r.Revision == toRevision {
			return r, nil
		}
	}
	return revision{}, apierr.New(apierr.NotFound, "revision %d not found", toRevision)
}

// RolloutHistory lists a workload's revisions, newest first.
func (c *Core) RolloutHistory(ctx context.Context, ref stream.ObjectRef) ([]RolloutRevision, error) {
	conn, err := c.conn(ctx, ref.Cluster)
	if err != nil {
		return nil, err
	}
	if err := requireResource(ref, "apps", rolloutResources...); err != nil {
		return nil, err
	}
	h, err := rolloutHistory(ctx, conn.Kube, ref)
	if err != nil {
		return nil, c.apiError(ref.Cluster, conn, err)
	}
	out := make([]RolloutRevision, len(h.revisions))
	for i, r := range h.revisions {
		out[i] = r.RolloutRevision
	}
	return out, nil
}

// rolloutHistory reads the revisions of ref: a Deployment's ReplicaSets, or
// the ControllerRevisions of a StatefulSet or DaemonSet.
func rolloutHistory(ctx context.Context, kube kubernetes.Interface, ref stream.ObjectRef) (history, error) {
	var (
		h history
		// current names the live revision's object; empty means the newest.
		current  string
		owner    metav1.Object
		selector *metav1.LabelSelector
	)
	apps := kube.AppsV1()
	switch ref.GVR.Resource {
	case "deployments":
		return deploymentHistory(ctx, kube, ref)
	case "statefulsets":
		s, err := apps.StatefulSets(ref.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
		if err != nil {
			return h, err
		}
		owner, selector, current = s, s.Spec.Selector, s.Status.UpdateRevision
	default:
		d, err := apps.DaemonSets(ref.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
		if err != nil {
			return h, err
		}
		owner, selector = d, d.Spec.Selector
	}
	opts, err := selectorOptions(selector)
	if err != nil {
		return h, err
	}
	list, err := apps.ControllerRevisions(ref.Namespace).List(ctx, opts)
	if err != nil {
		return h, err
	}
	for i := range list.Items {
		cr := &list.Items[i]
		if !metav1.IsControlledBy(cr, owner) {
			continue
		}
		var data struct {
			Spec struct {
				Template corev1.PodTemplateSpec `json:"template"`
			} `json:"spec"`
		}
		if err := json.Unmarshal(cr.Data.Raw, &data); err != nil {
			return h, apierr.New(apierr.Internal, "decode revision %d: %v", cr.Revision, err)
		}
		h.revisions = append(h.revisions, revision{
			RolloutRevision: RolloutRevision{
				Revision: cr.Revision, ChangeCause: cr.Annotations[changeCauseAnnotation],
				Image: images(&data.Spec.Template), CreatedAt: cr.CreationTimestamp.Time,
				Current: cr.Name == current,
			},
			patchType: types.StrategicMergePatchType,
			patch:     cr.Data.Raw,
		})
	}
	h.sort()
	if current == "" && len(h.revisions) > 0 {
		h.revisions[0].Current = true
	}
	return h, nil
}

func deploymentHistory(ctx context.Context, kube kubernetes.Interface, ref stream.ObjectRef) (history, error) {
	var h history
	d, err := kube.AppsV1().Deployments(ref.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		return h, err
	}
	h.paused = d.Spec.Paused
	opts, err := selectorOptions(d.Spec.Selector)
	if err != nil {
		return h, err
	}
	list, err := kube.AppsV1().ReplicaSets(ref.Namespace).List(ctx, opts)
	if err != nil {
		return h, err
	}
	for i := range list.Items {
		rs := &list.Items[i]
		n, err := strconv.ParseInt(rs.Annotations[revisionAnnotation], 10, 64)
		if err != nil || !metav1.IsControlledBy(rs, d) {
			continue
		}
		patch, err := undoPatch(d, rs)
		if err != nil {
			return h, err
		}
		h.revisions = append(h.revisions, revision{
			RolloutRevision: RolloutRevision{
				Revision: n, ChangeCause: rs.Annotations[changeCauseAnnotation],
				Image: images(&rs.Spec.Template), CreatedAt: rs.CreationTimestamp.Time,
				Current: rs.Annotations[revisionAnnotation] == d.Annotations[revisionAnnotation],
			},
			patchType: types.JSONPatchType,
			patch:     patch,
		})
	}
	h.sort()
	return h, nil
}

// undoPatch restores rs's pod template and annotations on d.
func undoPatch(d *appsv1.Deployment, rs *appsv1.ReplicaSet) ([]byte, error) {
	template := rs.Spec.Template.DeepCopy()
	delete(template.Labels, appsv1.DefaultDeploymentUniqueLabelKey)
	annotations := maps.Clone(rs.Annotations)
	if annotations == nil {
		annotations = map[string]string{}
	}
	for _, k := range keptOnUndo {
		delete(annotations, k)
		if v, ok := d.Annotations[k]; ok {
			annotations[k] = v
		}
	}
	b, err := json.Marshal([]map[string]any{
		{"op": "replace", "path": "/spec/template", "value": template},
		{"op": "add", "path": "/metadata/annotations", "value": annotations},
	})
	if err != nil {
		return nil, fmt.Errorf("encode patch: %w", err)
	}
	return b, nil
}

func (h *history) sort() {
	slices.SortFunc(h.revisions, func(a, b revision) int { return cmp.Compare(b.Revision, a.Revision) })
}

func selectorOptions(s *metav1.LabelSelector) (metav1.ListOptions, error) {
	sel, err := metav1.LabelSelectorAsSelector(s)
	if err != nil {
		return metav1.ListOptions{}, apierr.New(apierr.Invalid, "invalid selector: %v", err)
	}
	return metav1.ListOptions{LabelSelector: sel.String()}, nil
}

func images(t *corev1.PodTemplateSpec) []string {
	out := make([]string, len(t.Spec.Containers))
	for i, c := range t.Spec.Containers {
		out[i] = c.Image
	}
	return out
}
