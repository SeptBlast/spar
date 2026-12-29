//go:build envtest

package envtest

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/core"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

// The envtest API server runs no controllers or kubelet: ReplicaSets, PDB
// status and pod status are written here as they would be.

func TestEnvtestScaleRolloutUndo(t *testing.T) {
	ctx := context.Background()
	ns := createNamespace(t, "rollout")
	b := adminBackend(t, backendOpts{})
	ref := stream.ObjectRef{Cluster: b.id, GVR: resources.GVR{Group: "apps", Version: "v1", Resource: "deployments"}, Namespace: ns, Name: "web"}
	labels := map[string]string{"app": "web"}
	template := func(image string) corev1.PodTemplateSpec {
		return corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Labels: labels},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: image}}},
		}
	}
	deployments := adminKube.AppsV1().Deployments(ns)
	d, err := deployments.Create(ctx, &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Annotations: map[string]string{"deployment.kubernetes.io/revision": "2"}},
		Spec:       appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: labels}, Template: template("web:v2")},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	for rev, image := range map[string]string{"1": "web:v1", "2": "web:v2"} {
		_, err := adminKube.AppsV1().ReplicaSets(ns).Create(ctx, &appsv1.ReplicaSet{
			ObjectMeta: metav1.ObjectMeta{
				Name: "web-" + rev, Labels: labels,
				Annotations:     map[string]string{"deployment.kubernetes.io/revision": rev},
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(d, appsv1.SchemeGroupVersion.WithKind("Deployment"))},
			},
			Spec: appsv1.ReplicaSetSpec{Selector: &metav1.LabelSelector{MatchLabels: labels}, Template: template(image)},
		}, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	get := func() *appsv1.Deployment {
		d, err := deployments.Get(ctx, "web", metav1.GetOptions{})
		require.NoError(t, err)
		return d
	}

	require.NoError(t, b.core.Scale(ctx, ref, 3, core.ActionOptions{}))
	assert.EqualValues(t, 3, *get().Spec.Replicas)

	require.NoError(t, b.core.Rollout(ctx, ref, "restart", 0))
	assert.NotEmpty(t, get().Spec.Template.Annotations["kubectl.kubernetes.io/restartedAt"])

	revs, err := b.core.RolloutHistory(ctx, ref)
	require.NoError(t, err)
	require.Len(t, revs, 2)
	assert.True(t, revs[0].Current)

	require.NoError(t, b.core.Rollout(ctx, ref, "undo", 0))
	got := get()
	assert.Equal(t, "web:v1", got.Spec.Template.Spec.Containers[0].Image)
	assert.Empty(t, got.Spec.Template.Annotations, "the old template has no restart annotation")
}

func TestEnvtestCronJobTrigger(t *testing.T) {
	ctx := context.Background()
	ns := createNamespace(t, "cron")
	b := adminBackend(t, backendOpts{})
	_, err := adminKube.BatchV1().CronJobs(ns).Create(ctx, &batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: "report"},
		Spec: batchv1.CronJobSpec{Schedule: "0 0 * * *", JobTemplate: batchv1.JobTemplateSpec{
			Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				RestartPolicy: corev1.RestartPolicyNever,
				Containers:    []corev1.Container{{Name: "c", Image: "busybox"}},
			}}},
		}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	ref := stream.ObjectRef{Cluster: b.id, GVR: resources.GVR{Group: "batch", Version: "v1", Resource: "cronjobs"}, Namespace: ns, Name: "report"}

	name, err := b.core.TriggerCronJob(ctx, ref)
	require.NoError(t, err)
	job, err := adminKube.BatchV1().Jobs(ns).Get(ctx, name, metav1.GetOptions{})
	require.NoError(t, err)
	require.NotNil(t, metav1.GetControllerOf(job))
	assert.Equal(t, "report", metav1.GetControllerOf(job).Name)

	require.NoError(t, b.core.SuspendCronJob(ctx, ref, true))
	cron, err := adminKube.BatchV1().CronJobs(ns).Get(ctx, "report", metav1.GetOptions{})
	require.NoError(t, err)
	assert.True(t, *cron.Spec.Suspend)
}

func TestEnvtestCordonAndDrain(t *testing.T) {
	ctx := context.Background()
	ns := createNamespace(t, "drain")
	b := adminBackend(t, backendOpts{})
	const node = "drain-node"
	_, err := adminKube.CoreV1().Nodes().Create(ctx, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: node}}, metav1.CreateOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = adminKube.CoreV1().Nodes().Delete(context.Background(), node, metav1.DeleteOptions{}) })
	ref := stream.ObjectRef{Cluster: b.id, GVR: resources.GVR{Version: "v1", Resource: "nodes"}, Name: node}
	unschedulable := func() bool {
		n, err := adminKube.CoreV1().Nodes().Get(ctx, node, metav1.GetOptions{})
		require.NoError(t, err)
		return n.Spec.Unschedulable
	}

	require.NoError(t, b.core.Cordon(ctx, ref, true))
	assert.True(t, unschedulable())
	require.NoError(t, b.core.Cordon(ctx, ref, false))
	assert.False(t, unschedulable())

	// envtest has no ServiceAccount controller, which pod admission needs.
	_, err = adminKube.CoreV1().ServiceAccounts(ns).Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "default"}}, metav1.CreateOptions{})
	if !apierrors.IsAlreadyExists(err) {
		require.NoError(t, err)
	}
	for _, name := range []string{"free", "guarded"} {
		pod := podSpec(name, map[string]string{"app": name})
		pod.Spec.NodeName = node
		controller := true
		pod.OwnerReferences = []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "rs", UID: "rs-uid", Controller: &controller}}
		created, err := adminKube.CoreV1().Pods(ns).Create(ctx, pod, metav1.CreateOptions{})
		require.NoError(t, err)
		created.Status.Phase = corev1.PodRunning
		created.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		_, err = adminKube.CoreV1().Pods(ns).UpdateStatus(ctx, created, metav1.UpdateOptions{})
		require.NoError(t, err)
	}
	pdbs := adminKube.PolicyV1().PodDisruptionBudgets(ns)
	_, err = pdbs.Create(ctx, &policyv1.PodDisruptionBudget{
		ObjectMeta: metav1.ObjectMeta{Name: "guard"},
		Spec:       policyv1.PodDisruptionBudgetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "guarded"}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	opts := core.DrainOptions{IgnoreDaemonSets: true, GracePeriodSeconds: 0, TimeoutSeconds: 60}
	plan, err := b.core.DrainPreview(ctx, ref, opts)
	require.NoError(t, err)
	require.Len(t, plan.Evict, 1)
	assert.Equal(t, "free", plan.Evict[0].Name)
	require.Len(t, plan.Blocked, 1)
	assert.Equal(t, []string{"guarded", "guard"}, []string{plan.Blocked[0].Name, plan.Blocked[0].PDB})

	require.NoError(t, pdbs.Delete(ctx, "guard", metav1.DeleteOptions{}))
	id, err := b.core.Drain(ctx, ref, opts)
	require.NoError(t, err)
	var lines []string
	require.Eventually(t, func() bool {
		b.ev.mu.Lock()
		defer b.ev.mu.Unlock()
		lines = nil
		for _, e := range b.ev.events {
			if e.SessionID != id {
				continue
			}
			if e.Type == "session-closed" {
				assert.Nil(t, e.Error)
				return true
			}
			lines = append(lines, e.Lines...)
		}
		return false
	}, time.Minute, 50*time.Millisecond)
	assert.True(t, slices.Contains(lines, "drained"), "lines: %v", lines)
	assert.True(t, unschedulable())
	left, err := adminKube.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	assert.Empty(t, left.Items)
}

func TestEnvtestStatefulSetAndDaemonSetUndo(t *testing.T) {
	ctx := context.Background()
	ns := createNamespace(t, "revisions")
	b := adminBackend(t, backendOpts{})
	labels := map[string]string{"app": "db"}
	selector := &metav1.LabelSelector{MatchLabels: labels}
	template := corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{Labels: labels, Annotations: map[string]string{"extra": "new"}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "db:v2"}}},
	}
	revisions := func(owner metav1.Object, kind string) {
		for rev, image := range []string{"db:v1", "db:v2"} {
			_, err := adminKube.AppsV1().ControllerRevisions(ns).Create(ctx, &appsv1.ControllerRevision{
				ObjectMeta: metav1.ObjectMeta{
					Name: fmt.Sprintf("%s-%d", owner.GetName(), rev+1), Labels: labels,
					OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(owner, appsv1.SchemeGroupVersion.WithKind(kind))},
				},
				Revision: int64(rev + 1),
				Data: runtime.RawExtension{Raw: []byte(fmt.Sprintf(
					`{"spec":{"template":{"$patch":"replace","metadata":{"labels":{"app":"db"}},"spec":{"containers":[{"name":"c","image":%q}]}}}}`, image))},
			}, metav1.CreateOptions{})
			require.NoError(t, err)
		}
	}
	undo := func(resource, name string) {
		ref := stream.ObjectRef{Cluster: b.id, GVR: resources.GVR{Group: "apps", Version: "v1", Resource: resource}, Namespace: ns, Name: name}
		require.NoError(t, b.core.Rollout(ctx, ref, "undo", 0))
	}
	restored := func(got corev1.PodTemplateSpec) {
		assert.Equal(t, "db:v1", got.Spec.Containers[0].Image)
		assert.Empty(t, got.Annotations, "the template is replaced, not merged")
	}

	sets := adminKube.AppsV1().StatefulSets(ns)
	sts, err := sets.Create(ctx, &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "db"},
		Spec:       appsv1.StatefulSetSpec{Selector: selector, Template: template},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	revisions(sts, "StatefulSet")
	sts.Status.UpdateRevision = "db-2"
	_, err = sets.UpdateStatus(ctx, sts, metav1.UpdateOptions{})
	require.NoError(t, err)
	undo("statefulsets", "db")
	sts, err = sets.Get(ctx, "db", metav1.GetOptions{})
	require.NoError(t, err)
	restored(sts.Spec.Template)

	daemons := adminKube.AppsV1().DaemonSets(ns)
	ds, err := daemons.Create(ctx, &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "agent"},
		Spec:       appsv1.DaemonSetSpec{Selector: selector, Template: template},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	revisions(ds, "DaemonSet")
	undo("daemonsets", "agent")
	ds, err = daemons.Get(ctx, "agent", metav1.GetOptions{})
	require.NoError(t, err)
	restored(ds.Spec.Template)
}
