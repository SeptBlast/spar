package core

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	utilrand "k8s.io/apimachinery/pkg/util/rand"
	"k8s.io/client-go/rest"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

const (
	restartedAtAnnotation = "kubectl.kubernetes.io/restartedAt"
	instantiateAnnotation = "cronjob.kubernetes.io/instantiate"

	// maxJobName is the longest Job name: it is also a label value.
	maxJobName = 63
	// bulkDeleteWorkers bounds DeleteMany's concurrent requests.
	bulkDeleteWorkers = 4
	// bulkDeleteTimeout bounds each delete of DeleteMany.
	bulkDeleteTimeout = 30 * time.Second

	confirmNameMessage = "type the object name to confirm"
	readOnlyMessage    = "cluster is read-only"
	// bulkConfirmPrefix starts DeleteMany's token message, which holds only
	// a count and so is safe to audit.
	bulkConfirmPrefix = `type "delete `
)

// ActionOptions tunes a workload action. Where the production guard applies
// Confirm must equal the object name.
type ActionOptions struct {
	Confirm string `json:"confirm"`
}

// DeleteResult is the outcome of one object of DeleteMany; Error is nil when
// it was deleted.
type DeleteResult struct {
	Ref   stream.ObjectRef `json:"ref"`
	Error *apierr.Error    `json:"error,omitempty"`
}

// validGVR refuses a resource type whose parts could make another API path
// than the one they name: client-go joins them into the URL, resolving "..",
// so "configmaps/../secrets" would read Secrets past every check on them. Only
// the core group is empty.
func validGVR(g resources.GVR) error {
	for _, s := range []string{g.Group, g.Version, g.Resource} {
		if len(rest.IsValidPathSegmentName(s)) != 0 {
			return apierr.New(apierr.Invalid, "invalid resource type")
		}
	}
	if g.Version == "" || g.Resource == "" {
		return apierr.New(apierr.Invalid, "invalid resource type")
	}
	return nil
}

// validRef is validGVR for a ref to one object, whose namespace and name are
// path segments too. Every method that builds a request from a caller's ref
// checks it.
func validRef(ref stream.ObjectRef) error {
	if ref.Name == "" || len(rest.IsValidPathSegmentName(ref.Name)) != 0 || len(rest.IsValidPathSegmentName(ref.Namespace)) != 0 {
		return apierr.New(apierr.Invalid, "invalid object reference")
	}
	return validGVR(ref.GVR)
}

// requireResource refuses a ref that does not name one object of group and
// one of the resources.
func requireResource(ref stream.ObjectRef, group string, resources ...string) error {
	if ref.GVR.Group != group || !slices.Contains(resources, ref.GVR.Resource) {
		return apierr.New(apierr.Invalid, "action not supported for %s", gvrString(ref.GVR))
	}
	if ref.Name == "" || (ref.GVR.Resource != "nodes" && ref.Namespace == "") {
		return apierr.New(apierr.Invalid, "namespace and name are required")
	}
	return validRef(ref)
}

// writeConn is conn for a mutation: read-only clusters are refused.
func (c *Core) writeConn(ctx context.Context, id string) (*cluster.Conn, error) {
	if c.tags(id).ReadOnly {
		return nil, apierr.New(apierr.Forbidden, readOnlyMessage)
	}
	return c.conn(ctx, id)
}

// recordAction audits verb on ref with its parameters.
func (c *Core) recordAction(verb string, ref stream.ObjectRef, detail string, err error) {
	e := auditEntry(verb, ref)
	e.Detail = detail
	c.recordEntry(e, err)
}

// mergePatch applies a JSON merge patch to ref, or to its subresource.
func (c *Core) mergePatch(ctx context.Context, conn *cluster.Conn, ref stream.ObjectRef, patch map[string]any, subresources ...string) error {
	b, err := json.Marshal(patch)
	if err != nil {
		return apierr.New(apierr.Internal, "encode patch: %v", err)
	}
	if _, err := resourceFor(conn.Dynamic, ref).Patch(ctx, ref.Name, types.MergePatchType, b, metav1.PatchOptions{}, subresources...); err != nil {
		return c.apiError(ref.Cluster, conn, err)
	}
	return nil
}

// Scale sets the replicas of a Deployment, StatefulSet or ReplicaSet through
// its scale subresource. Scaling to zero on a production cluster needs
// Confirm to equal the object name.
func (c *Core) Scale(ctx context.Context, ref stream.ObjectRef, replicas int32, opts ActionOptions) (err error) {
	defer func() { c.recordAction("scale", ref, "replicas="+strconv.Itoa(int(replicas)), err) }()
	conn, err := c.writeConn(ctx, ref.Cluster)
	if err != nil {
		return err
	}
	if err := requireResource(ref, "apps", "deployments", "statefulsets", "replicasets"); err != nil {
		return err
	}
	if replicas < 0 {
		return apierr.New(apierr.Invalid, "replicas must not be negative")
	}
	if replicas == 0 && c.tags(ref.Cluster).Production && opts.Confirm != ref.Name {
		return apierr.New(apierr.Invalid, confirmNameMessage)
	}
	return c.mergePatch(ctx, conn, ref, map[string]any{"spec": map[string]any{"replicas": replicas}}, "scale")
}

// TriggerCronJob creates a Job from the CronJob's template, as
// `kubectl create job --from` does, and returns its name.
func (c *Core) TriggerCronJob(ctx context.Context, ref stream.ObjectRef) (name string, err error) {
	defer func() {
		detail := ""
		if name != "" {
			detail = "job=" + name
		}
		c.recordAction("trigger-cronjob", ref, detail, err)
	}()
	conn, err := c.writeConn(ctx, ref.Cluster)
	if err != nil {
		return "", err
	}
	if err := requireResource(ref, "batch", "cronjobs"); err != nil {
		return "", err
	}
	cron, err := conn.Kube.BatchV1().CronJobs(ref.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		return "", c.apiError(ref.Cluster, conn, err)
	}
	job := manualJob(cron)
	if _, err := conn.Kube.BatchV1().Jobs(ref.Namespace).Create(ctx, job, metav1.CreateOptions{}); err != nil {
		return "", c.apiError(ref.Cluster, conn, err)
	}
	return job.Name, nil
}

func manualJob(cron *batchv1.CronJob) *batchv1.Job {
	suffix := "-manual-" + utilrand.String(5)
	base := cron.Name
	if n := maxJobName - len(suffix); len(base) > n {
		base = strings.TrimRight(base[:n], ".-") // a name part cannot end in either
	}
	annotations := map[string]string{instantiateAnnotation: "manual"}
	for k, v := range cron.Spec.JobTemplate.Annotations {
		annotations[k] = v
	}
	controller := true
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        base + suffix,
			Namespace:   cron.Namespace,
			Labels:      cron.Spec.JobTemplate.Labels,
			Annotations: annotations,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: batchv1.SchemeGroupVersion.String(), Kind: "CronJob",
				Name: cron.Name, UID: cron.UID, Controller: &controller,
			}},
		},
		Spec: *cron.Spec.JobTemplate.Spec.DeepCopy(),
	}
}

// SuspendCronJob suspends or resumes a CronJob's schedule.
func (c *Core) SuspendCronJob(ctx context.Context, ref stream.ObjectRef, suspend bool) (err error) {
	defer func() { c.recordAction("suspend-cronjob", ref, fmt.Sprintf("suspend=%t", suspend), err) }()
	conn, err := c.writeConn(ctx, ref.Cluster)
	if err != nil {
		return err
	}
	if err := requireResource(ref, "batch", "cronjobs"); err != nil {
		return err
	}
	return c.mergePatch(ctx, conn, ref, map[string]any{"spec": map[string]any{"suspend": suspend}})
}

// Cordon marks a Node unschedulable, or schedulable again.
func (c *Core) Cordon(ctx context.Context, ref stream.ObjectRef, unschedulable bool) (err error) {
	defer func() { c.recordAction("cordon", ref, fmt.Sprintf("unschedulable=%t", unschedulable), err) }()
	conn, err := c.writeConn(ctx, ref.Cluster)
	if err != nil {
		return err
	}
	if err := requireResource(ref, "", "nodes"); err != nil {
		return err
	}
	return c.cordon(ctx, conn, ref, unschedulable)
}

func (c *Core) cordon(ctx context.Context, conn *cluster.Conn, ref stream.ObjectRef, unschedulable bool) error {
	return c.mergePatch(ctx, conn, ref, map[string]any{"spec": map[string]any{"unschedulable": unschedulable}})
}

// DeleteMany deletes refs, at most bulkDeleteWorkers at a time, and returns
// one result per ref in order. On a production cluster Confirm must be
// "delete <n>", n being the number of refs on that cluster; objects on
// read-only clusters are refused. Each object is audited. Each delete has its
// own timeout, so a large batch outlives the deadline of ctx.
func (c *Core) DeleteMany(ctx context.Context, refs []stream.ObjectRef, opts DeleteOptions) ([]DeleteResult, error) {
	perCluster := map[string]int{}
	for _, ref := range refs {
		perCluster[ref.Cluster]++
	}
	results := make([]DeleteResult, len(refs))
	slots := make(chan struct{}, bulkDeleteWorkers)
	var wg sync.WaitGroup
	for i, ref := range refs {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			itemCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bulkDeleteTimeout)
			defer cancel()
			err := c.deleteOne(itemCtx, ref, perCluster[ref.Cluster], opts.Confirm)
			c.recordAction("delete", ref, fmt.Sprintf("bulk delete of %d", perCluster[ref.Cluster]), err)
			results[i] = DeleteResult{Ref: ref, Error: apierr.As(err)}
		})
	}
	wg.Wait()
	return results, nil
}

func (c *Core) deleteOne(ctx context.Context, ref stream.ObjectRef, count int, confirm string) error {
	if err := validRef(ref); err != nil {
		return err
	}
	tags := c.tags(ref.Cluster)
	if tags.ReadOnly {
		return apierr.New(apierr.Forbidden, readOnlyMessage)
	}
	if tags.Production && confirm != "delete "+strconv.Itoa(count) {
		return apierr.New(apierr.Invalid, `%s%d" to confirm`, bulkConfirmPrefix, count)
	}
	conn, err := c.conn(ctx, ref.Cluster)
	if err != nil {
		return err
	}
	if err := resourceFor(conn.Dynamic, ref).Delete(ctx, ref.Name, metav1.DeleteOptions{}); err != nil {
		return c.apiError(ref.Cluster, conn, err)
	}
	return nil
}
