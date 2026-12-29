package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

func objRef(cluster, group, resource, ns, name string) stream.ObjectRef {
	return stream.ObjectRef{
		Cluster: cluster, GVR: resources.GVR{Group: group, Version: "v1", Resource: resource},
		Namespace: ns, Name: name,
	}
}

// createDynamic creates obj in cluster's fake dynamic client at ref.
func createDynamic(t *testing.T, f *fixture, ref stream.ObjectRef, obj runtime.Object) {
	t.Helper()
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	require.NoError(t, err)
	_, err = resourceFor(f.clusters[ref.Cluster].dyn, ref).Create(context.Background(), &unstructured.Unstructured{Object: m}, metav1.CreateOptions{})
	require.NoError(t, err)
	f.clusters[ref.Cluster].dyn.ClearActions()
}

func getDynamic(t *testing.T, f *fixture, ref stream.ObjectRef) *unstructured.Unstructured {
	t.Helper()
	u, err := resourceFor(f.clusters[ref.Cluster].dyn, ref).Get(context.Background(), ref.Name, metav1.GetOptions{})
	require.NoError(t, err)
	return u
}

func addKube(t *testing.T, f *fixture, cluster string, objs ...runtime.Object) {
	t.Helper()
	for _, o := range objs {
		require.NoError(t, f.clusters[cluster].kube.Tracker().Add(o.DeepCopyObject()))
	}
}

func deploymentObj(replicas int32) *appsv1.Deployment {
	return &appsv1.Deployment{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{
			Name: "web", Namespace: "default", UID: "uid-web",
			Annotations: map[string]string{revisionAnnotation: "2"},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
			Template: podTemplate("web:v2"),
		},
	}
}

func podTemplate(image string) corev1.PodTemplateSpec {
	return corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "web"}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: image}}},
	}
}

func controlledBy(kind, name, uid string) []metav1.OwnerReference {
	yes := true
	return []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: kind, Name: name, UID: types.UID(uid), Controller: &yes}}
}

func replicaSet(rev int, image, cause string) *appsv1.ReplicaSet {
	template := podTemplate(image)
	template.Labels["pod-template-hash"] = fmt.Sprintf("h%d", rev)
	return &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name: fmt.Sprintf("web-h%d", rev), Namespace: "default",
			Labels:          map[string]string{"app": "web"},
			Annotations:     map[string]string{revisionAnnotation: fmt.Sprint(rev), changeCauseAnnotation: cause},
			OwnerReferences: controlledBy("Deployment", "web", "uid-web"),
		},
		Spec: appsv1.ReplicaSetSpec{Template: template},
	}
}

func scaleActions(f *fixture, cluster string) []k8stesting.PatchAction {
	var out []k8stesting.PatchAction
	for _, a := range f.clusters[cluster].dyn.Actions() {
		if p, ok := a.(k8stesting.PatchAction); ok {
			out = append(out, p)
		}
	}
	return out
}

func TestScale(t *testing.T) {
	for _, tt := range []struct {
		name     string
		cluster  string
		replicas int32
		confirm  string
		code     apierr.Code
	}{
		{name: "up", cluster: "dev", replicas: 5},
		{name: "dev to zero", cluster: "dev", replicas: 0},
		{name: "production to zero without token", cluster: "prod", replicas: 0, code: apierr.Invalid},
		{name: "production to zero wrong token", cluster: "prod", replicas: 0, confirm: "we", code: apierr.Invalid},
		{name: "production to zero", cluster: "prod", replicas: 0, confirm: "web"},
		{name: "production up needs none", cluster: "prod", replicas: 4},
		{name: "negative", cluster: "dev", replicas: -1, code: apierr.Invalid},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			ref := objRef(tt.cluster, "apps", "deployments", "default", "web")
			createDynamic(t, f, ref, deploymentObj(2))

			err := f.core.Scale(context.Background(), ref, tt.replicas, ActionOptions{Confirm: tt.confirm})

			e := lastEntry(t, f)
			assert.Equal(t, []string{"scale", "web", fmt.Sprintf("replicas=%d", tt.replicas)}, []string{e.Verb, e.Name, e.Detail})
			if tt.code != "" {
				assert.Equal(t, tt.code, codeOf(t, err))
				assert.Empty(t, scaleActions(f, tt.cluster))
				assert.Equal(t, "error", e.Result)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "ok", e.Result)
			patches := scaleActions(f, tt.cluster)
			require.Len(t, patches, 1)
			assert.Equal(t, "scale", patches[0].GetSubresource())
			got, ok := replicasOf(getDynamic(t, f, ref))
			require.True(t, ok)
			assert.EqualValues(t, tt.replicas, got)
		})
	}
}

func TestActionsRefuseOtherResources(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	cm := objRef("dev", "", "configmaps", "default", "cm1")
	for name, call := range map[string]func() error{
		"scale":   func() error { return f.core.Scale(ctx, cm, 1, ActionOptions{}) },
		"rollout": func() error { return f.core.Rollout(ctx, cm, "restart", 0) },
		"history": func() error { _, err := f.core.RolloutHistory(ctx, cm); return err },
		"trigger": func() error { _, err := f.core.TriggerCronJob(ctx, cm); return err },
		"suspend": func() error { return f.core.SuspendCronJob(ctx, cm, true) },
		"cordon":  func() error { return f.core.Cordon(ctx, cm, true) },
		"preview": func() error { _, err := f.core.DrainPreview(ctx, cm, DrainOptions{}); return err },
		"drain":   func() error { _, err := f.core.Drain(ctx, cm, DrainOptions{}); return err },
		"pause sts": func() error {
			return f.core.Rollout(ctx, objRef("dev", "apps", "statefulsets", "default", "s"), "pause", 0)
		},
		"unknown action": func() error {
			return f.core.Rollout(ctx, objRef("dev", "apps", "deployments", "default", "web"), "explode", 0)
		},
	} {
		assert.Equal(t, apierr.Invalid, codeOf(t, call()), name)
	}
}

func TestRolloutRestartPauseResume(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	ref := objRef("dev", "apps", "deployments", "default", "web")
	createDynamic(t, f, ref, deploymentObj(1))
	addKube(t, f, "dev", deploymentObj(1))

	require.NoError(t, f.core.Rollout(ctx, ref, "restart", 0))
	at, _, _ := unstructured.NestedString(getDynamic(t, f, ref).Object, "spec", "template", "metadata", "annotations", restartedAtAnnotation)
	assert.NotEmpty(t, at)
	assert.Equal(t, "action=restart", lastEntry(t, f).Detail)

	require.NoError(t, f.core.Rollout(ctx, ref, "pause", 0))
	paused, _, _ := unstructured.NestedBool(getDynamic(t, f, ref).Object, "spec", "paused")
	assert.True(t, paused)
	require.NoError(t, f.core.Rollout(ctx, ref, "resume", 0))
	paused, _, _ = unstructured.NestedBool(getDynamic(t, f, ref).Object, "spec", "paused")
	assert.False(t, paused)
}

func TestPausedDeploymentRefusesRestartAndUndo(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := deploymentObj(1)
	d.Spec.Paused = true
	addKube(t, f, "dev", d, replicaSet(1, "web:v1", ""), replicaSet(2, "web:v2", ""))
	ref := objRef("dev", "apps", "deployments", "default", "web")

	for _, action := range []string{"restart", "undo"} {
		assert.Equal(t, apierr.Invalid, codeOf(t, f.core.Rollout(ctx, ref, action, 0)), action)
	}
}

func TestDeploymentHistoryAndUndo(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	foreign := replicaSet(9, "other:v9", "")
	foreign.OwnerReferences = controlledBy("Deployment", "other", "uid-other")
	addKube(t, f, "dev", deploymentObj(1), replicaSet(1, "web:v1", "first"), replicaSet(2, "web:v2", "second"), foreign)
	ref := objRef("dev", "apps", "deployments", "default", "web")

	revs, err := f.core.RolloutHistory(ctx, ref)
	require.NoError(t, err)
	require.Len(t, revs, 2)
	assert.Equal(t, []int64{2, 1}, []int64{revs[0].Revision, revs[1].Revision})
	assert.Equal(t, []bool{true, false}, []bool{revs[0].Current, revs[1].Current})
	assert.Equal(t, []string{"web:v1"}, revs[1].Image)
	assert.Equal(t, "first", revs[1].ChangeCause)

	assert.Equal(t, apierr.NotFound, codeOf(t, f.core.Rollout(ctx, ref, "undo", 7)))

	require.NoError(t, f.core.Rollout(ctx, ref, "undo", 0))
	d, err := f.clusters["dev"].kube.AppsV1().Deployments("default").Get(ctx, "web", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, "web:v1", d.Spec.Template.Spec.Containers[0].Image)
	assert.NotContains(t, d.Spec.Template.Labels, "pod-template-hash")
	assert.Equal(t, "first", d.Annotations[changeCauseAnnotation])
	assert.Equal(t, "2", d.Annotations[revisionAnnotation], "the controller owns the revision")
	assert.Equal(t, "action=undo toRevision=0", lastEntry(t, f).Detail)
}

func controllerRevision(rev int64, image, ownerKind, owner string) *appsv1.ControllerRevision {
	return &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name: fmt.Sprintf("%s-%d", owner, rev), Namespace: "default",
			Labels:          map[string]string{"app": "web"},
			OwnerReferences: controlledBy(ownerKind, owner, "uid-"+owner),
		},
		Revision: rev,
		Data: runtime.RawExtension{Raw: []byte(fmt.Sprintf(
			`{"spec":{"template":{"$patch":"replace","metadata":{"labels":{"app":"web"}},"spec":{"containers":[{"name":"c","image":%q}]}}}}`, image))},
	}
}

func TestStatefulSetAndDaemonSetHistoryAndUndo(t *testing.T) {
	ctx := context.Background()
	selector := &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}}
	meta := func(name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Name: name, Namespace: "default", UID: types.UID("uid-" + name)}
	}
	for _, tt := range []struct {
		resource, kind string
		obj            runtime.Object
		current        int64
		image          func(*fixture) string
	}{
		{
			resource: "statefulsets", kind: "StatefulSet", current: 3,
			obj: &appsv1.StatefulSet{
				ObjectMeta: meta("db"), Spec: appsv1.StatefulSetSpec{Selector: selector, Template: podTemplate("db:v3")},
				Status: appsv1.StatefulSetStatus{UpdateRevision: "db-3"},
			},
			image: func(f *fixture) string {
				s, err := f.clusters["dev"].kube.AppsV1().StatefulSets("default").Get(ctx, "db", metav1.GetOptions{})
				require.NoError(t, err)
				return s.Spec.Template.Spec.Containers[0].Image
			},
		},
		{
			resource: "daemonsets", kind: "DaemonSet", current: 3,
			obj: &appsv1.DaemonSet{ObjectMeta: meta("db"), Spec: appsv1.DaemonSetSpec{Selector: selector, Template: podTemplate("db:v3")}},
			image: func(f *fixture) string {
				d, err := f.clusters["dev"].kube.AppsV1().DaemonSets("default").Get(ctx, "db", metav1.GetOptions{})
				require.NoError(t, err)
				return d.Spec.Template.Spec.Containers[0].Image
			},
		},
	} {
		t.Run(tt.resource, func(t *testing.T) {
			f := newFixture(t)
			addKube(t, f, "dev", tt.obj,
				controllerRevision(1, "db:v1", tt.kind, "db"),
				controllerRevision(2, "db:v2", tt.kind, "db"),
				controllerRevision(3, "db:v3", tt.kind, "db"))
			ref := objRef("dev", "apps", tt.resource, "default", "db")

			revs, err := f.core.RolloutHistory(ctx, ref)
			require.NoError(t, err)
			require.Len(t, revs, 3)
			for _, r := range revs {
				assert.Equal(t, r.Revision == tt.current, r.Current, "revision %d", r.Revision)
			}

			require.NoError(t, f.core.Rollout(ctx, ref, "undo", 1))
			assert.Equal(t, "db:v1", tt.image(f))
			require.NoError(t, f.core.Rollout(ctx, ref, "undo", 0))
			assert.Equal(t, "db:v2", tt.image(f))
		})
	}
}

// A StatefulSet's update revision is current even before it is the newest.
func TestStatefulSetCurrentIsTheUpdateRevision(t *testing.T) {
	f := newFixture(t)
	addKube(t, f, "dev", &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "default", UID: "uid-db"},
		Spec:       appsv1.StatefulSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}}},
		Status:     appsv1.StatefulSetStatus{UpdateRevision: "db-1"},
	}, controllerRevision(1, "db:v1", "StatefulSet", "db"), controllerRevision(2, "db:v2", "StatefulSet", "db"))

	revs, err := f.core.RolloutHistory(context.Background(), objRef("dev", "apps", "statefulsets", "default", "db"))

	require.NoError(t, err)
	require.Len(t, revs, 2)
	assert.Equal(t, []bool{false, true}, []bool{revs[0].Current, revs[1].Current})
}

func TestManualJobNameStaysValid(t *testing.T) {
	name := strings.Repeat("a", 49) + ".bb" // truncation would end on the '.'
	job := manualJob(&batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Name: name}})
	assert.Empty(t, validation.IsDNS1123Subdomain(job.Name), job.Name)
}

func TestTriggerCronJob(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	long := strings.Repeat("n", 52)
	cron := &batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: long, Namespace: "default", UID: "uid-cron"},
		Spec: batchv1.CronJobSpec{Schedule: "* * * * *", JobTemplate: batchv1.JobTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"team": "a"}},
			Spec:       batchv1.JobSpec{Template: podTemplate("job:v1")},
		}},
	}
	addKube(t, f, "dev", cron)
	ref := objRef("dev", "batch", "cronjobs", "default", long)

	name, err := f.core.TriggerCronJob(ctx, ref)
	require.NoError(t, err)
	assert.Regexp(t, `^n+-manual-[a-z0-9]{5}$`, name)
	assert.Len(t, name, 63)

	job, err := f.clusters["dev"].kube.BatchV1().Jobs("default").Get(ctx, name, metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, "manual", job.Annotations[instantiateAnnotation])
	assert.Equal(t, "a", job.Labels["team"])
	assert.Equal(t, "job:v1", job.Spec.Template.Spec.Containers[0].Image)
	owner := metav1.GetControllerOf(job)
	require.NotNil(t, owner)
	assert.Equal(t, []string{"CronJob", long, "uid-cron"}, []string{owner.Kind, owner.Name, string(owner.UID)})
	assert.Equal(t, "job="+name, lastEntry(t, f).Detail)

	_, err = f.core.TriggerCronJob(ctx, objRef("dev", "batch", "cronjobs", "default", "missing"))
	assert.Equal(t, apierr.NotFound, codeOf(t, err))
}

func TestSuspendAndCordon(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	cron := objRef("dev", "batch", "cronjobs", "default", "c")
	createDynamic(t, f, cron, &batchv1.CronJob{
		TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "CronJob"}, ObjectMeta: metav1.ObjectMeta{Name: "c", Namespace: "default"},
	})
	node := objRef("dev", "", "nodes", "", "n1")
	createDynamic(t, f, node, &corev1.Node{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Node"}, ObjectMeta: metav1.ObjectMeta{Name: "n1"},
	})

	for _, on := range []bool{true, false} {
		require.NoError(t, f.core.SuspendCronJob(ctx, cron, on))
		got, _, _ := unstructured.NestedBool(getDynamic(t, f, cron).Object, "spec", "suspend")
		assert.Equal(t, on, got)
		assert.Equal(t, fmt.Sprintf("suspend=%t", on), lastEntry(t, f).Detail)

		require.NoError(t, f.core.Cordon(ctx, node, on))
		got, _, _ = unstructured.NestedBool(getDynamic(t, f, node).Object, "spec", "unschedulable")
		assert.Equal(t, on, got)
		assert.Equal(t, fmt.Sprintf("unschedulable=%t", on), lastEntry(t, f).Detail)
	}
}

func TestDeleteMany(t *testing.T) {
	ctx := context.Background()
	objs := []runtime.Object{configMap("a", "default", "1"), configMap("b", "default", "1")}
	refs := []stream.ObjectRef{
		objRef("prod", "", "configmaps", "default", "a"),
		objRef("ro", "", "configmaps", "default", "a"),
		objRef("dev", "", "configmaps", "default", "a"),
		objRef("prod", "", "configmaps", "default", "b"),
		objRef("dev", "", "configmaps", "default", "missing"),
	}
	exists := func(f *fixture, ref stream.ObjectRef) bool {
		_, err := resourceFor(f.clusters[ref.Cluster].dyn, ref).Get(ctx, ref.Name, metav1.GetOptions{})
		return err == nil
	}
	codes := func(res []DeleteResult) []apierr.Code {
		out := make([]apierr.Code, len(res))
		for i, r := range res {
			assert.Equal(t, refs[i], r.Ref, "results keep the order of refs")
			if r.Error != nil {
				out[i] = r.Error.Code
			}
		}
		return out
	}

	// The token counts the refs of the production cluster only.
	for _, confirm := range []string{"", "delete 5", "a"} {
		f := newFixture(t, objs...)
		res, err := f.core.DeleteMany(ctx, refs, DeleteOptions{Confirm: confirm})
		require.NoError(t, err)
		assert.Equal(t, []apierr.Code{apierr.Invalid, apierr.Forbidden, "", apierr.Invalid, apierr.NotFound}, codes(res), confirm)
		assert.True(t, exists(f, refs[0]))
		assert.True(t, exists(f, refs[1]))
		assert.False(t, exists(f, refs[2]))
	}

	f := newFixture(t, objs...)
	res, err := f.core.DeleteMany(ctx, refs, DeleteOptions{Confirm: "delete 2"})
	require.NoError(t, err)
	assert.Equal(t, []apierr.Code{"", apierr.Forbidden, "", "", apierr.NotFound}, codes(res))
	assert.False(t, exists(f, refs[0]))
	assert.False(t, exists(f, refs[3]))

	entries := f.audit.all()
	require.Len(t, entries, len(refs))
	for _, e := range entries {
		assert.Equal(t, "delete", e.Verb)
		assert.Contains(t, e.Detail, "bulk delete of ")
	}
}

func TestDeleteManyAuditsTheTokenMessage(t *testing.T) {
	f := newFixture(t)
	_, err := f.core.DeleteMany(context.Background(), []stream.ObjectRef{objRef("prod", "", "configmaps", "default", "a")}, DeleteOptions{})
	require.NoError(t, err)
	assert.Equal(t, `invalid: type "delete 1" to confirm`, lastEntry(t, f).Error)
}

func TestActionAPIErrorsAreClassified(t *testing.T) {
	f := newFixture(t)
	f.clusters["dev"].dyn.PrependReactor("patch", "deployments", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "apps", Resource: "deployments"}, "web", errors.New("no"))
	})
	err := f.core.Scale(context.Background(), objRef("dev", "apps", "deployments", "default", "web"), 1, ActionOptions{})
	assert.Equal(t, apierr.Forbidden, codeOf(t, err))
}

// slowDeletes is a dynamic client whose deletes take a while and, like a real
// client, fail once their context is over. It counts how many run at once.
type slowDeletes struct {
	dynamic.Interface
	running, peak *atomic.Int32
}

func (s slowDeletes) Resource(gvr schema.GroupVersionResource) dynamic.NamespaceableResourceInterface {
	return slowResource{NamespaceableResourceInterface: s.Interface.Resource(gvr), s: s}
}

type slowResource struct {
	dynamic.NamespaceableResourceInterface
	s slowDeletes
}

func (r slowResource) Namespace(ns string) dynamic.ResourceInterface {
	return slowNamespaced{ResourceInterface: r.NamespaceableResourceInterface.Namespace(ns), s: r.s}
}

type slowNamespaced struct {
	dynamic.ResourceInterface
	s slowDeletes
}

func (r slowNamespaced) Delete(ctx context.Context, name string, opts metav1.DeleteOptions, sub ...string) error {
	n := r.s.running.Add(1)
	defer r.s.running.Add(-1)
	for peak := r.s.peak.Load(); n > peak && !r.s.peak.CompareAndSwap(peak, n); peak = r.s.peak.Load() {
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(20 * time.Millisecond):
		return r.ResourceInterface.Delete(ctx, name, opts, sub...)
	}
}

func TestDeleteManyOutlivesTheCallDeadlineWithFourWorkers(t *testing.T) {
	var objs []runtime.Object
	var refs []stream.ObjectRef
	for i := range 12 {
		name := fmt.Sprintf("cm%d", i)
		objs = append(objs, configMap(name, "default", "1"))
		refs = append(refs, objRef("dev", "", "configmaps", "default", name))
	}
	f := newFixtureWith(t, false, objs...)
	slow := slowDeletes{Interface: f.clusters["dev"].dyn, running: &atomic.Int32{}, peak: &atomic.Int32{}}
	f.clusters["dev"].conn.Dynamic = slow
	require.NoError(t, f.core.ConnectCluster(context.Background(), "dev"))
	// 12 deletes, 4 at a time, take 60ms.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	res, err := f.core.DeleteMany(ctx, refs, DeleteOptions{})

	require.NoError(t, err)
	for _, r := range res {
		assert.Nil(t, r.Error, r.Ref.Name)
	}
	assert.EqualValues(t, 4, slow.peak.Load())
}
