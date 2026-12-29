package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/ops"
)

func nodePod(name string, mutate ...func(*corev1.Pod)) *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: "default", UID: types.UID("uid-" + name),
			Labels:          map[string]string{"app": name},
			OwnerReferences: controlledBy("ReplicaSet", "rs", "uid-rs"),
		},
		Spec: corev1.PodSpec{NodeName: "n1", Containers: []corev1.Container{{Name: "c", Image: "busybox"}}},
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		},
	}
	for _, m := range mutate {
		m(p)
	}
	return p
}

func budget(app string, allowed int32) *policyv1.PodDisruptionBudget {
	return &policyv1.PodDisruptionBudget{
		ObjectMeta: metav1.ObjectMeta{Name: app + "-pdb", Namespace: "default"},
		Spec:       policyv1.PodDisruptionBudgetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": app}}},
		Status:     policyv1.PodDisruptionBudgetStatus{DisruptionsAllowed: allowed},
	}
}

// drainFixture has node n1 on every cluster, with pods in dev and prod.
func drainFixture(t *testing.T, pods ...*corev1.Pod) *fixture {
	t.Helper()
	f := newFixture(t)
	f.core.drainRetryDelay = time.Millisecond
	node := &corev1.Node{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Node"}, ObjectMeta: metav1.ObjectMeta{Name: "n1"},
	}
	for _, id := range []string{"dev", "prod"} {
		createDynamic(t, f, objRef(id, "", "nodes", "", "n1"), node)
		addKube(t, f, id, node)
		for _, p := range pods {
			addKube(t, f, id, p)
		}
		fc := f.clusters[id]
		fc.disc.lists[0].APIResources = append(fc.disc.lists[0].APIResources,
			metav1.APIResource{Name: "pods/eviction", Kind: "Eviction", Group: "policy", Version: "v1"})
	}
	return f
}

// evictions makes every eviction delete its pod, after refuse(name) returns
// false, and returns the names evicted so far.
func evictions(f *fixture, id string, refuse func(name string) bool) func() []string {
	var mu sync.Mutex
	var done []string
	kube := f.clusters[id].kube
	kube.PrependReactor("create", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.GetSubresource() != "eviction" {
			return false, nil, nil
		}
		ev := a.(k8stesting.CreateAction).GetObject().(*policyv1.Eviction)
		if refuse != nil && refuse(ev.Name) {
			return true, nil, apierrors.NewTooManyRequests("disruption budget", 1)
		}
		mu.Lock()
		defer mu.Unlock()
		done = append(done, ev.Name)
		return true, nil, kube.Tracker().Delete(podGVR.ToSchema(), ev.Namespace, ev.Name)
	})
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), done...)
	}
}

// sessionEnd waits for session id to close and returns its lines and the
// closing event.
func sessionEnd(t *testing.T, f *fixture, id string) ([]string, event.Event) {
	t.Helper()
	var closed event.Event
	require.Eventually(t, func() bool {
		var ok bool
		closed, ok = f.events.find(func(e event.Event) bool { return e.Type == "session-closed" && e.SessionID == id })
		return ok
	}, 5*time.Second, 5*time.Millisecond)
	return sessionLines(f, id), closed
}

func sessionLines(f *fixture, id string) []string {
	f.events.mu.Lock()
	defer f.events.mu.Unlock()
	var lines []string
	for _, e := range f.events.evs {
		if e.Type == "session-data" && e.SessionID == id {
			lines = append(lines, e.Lines...)
		}
	}
	return lines
}

func TestDrainPreview(t *testing.T) {
	pods := []*corev1.Pod{
		nodePod("plain"),
		nodePod("guarded"),
		nodePod("allowed"),
		nodePod("bare", func(p *corev1.Pod) { p.OwnerReferences = nil }),
		nodePod("scratch", func(p *corev1.Pod) {
			p.Spec.Volumes = []corev1.Volume{{Name: "v", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}}
		}),
		nodePod("agent", func(p *corev1.Pod) { p.OwnerReferences = controlledBy("DaemonSet", "agent", "uid-agent") }),
		nodePod("static", func(p *corev1.Pod) {
			p.OwnerReferences = nil
			p.Annotations = map[string]string{corev1.MirrorPodAnnotationKey: "x"}
		}),
	}
	f := drainFixture(t, pods...)
	addKube(t, f, "dev", &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default"}},
		budget("guarded", 0), budget("allowed", 1))
	ref := objRef("dev", "", "nodes", "", "n1")
	byName := func(ps []DrainPod) map[string]DrainPod {
		m := map[string]DrainPod{}
		for _, p := range ps {
			m[p.Name] = p
		}
		return m
	}
	names := func(ps []DrainPod) []string {
		var out []string
		for _, p := range ps {
			out = append(out, p.Name)
		}
		return out
	}

	plan, err := f.core.DrainPreview(context.Background(), ref, DrainOptions{IgnoreDaemonSets: true, GracePeriodSeconds: -1})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"plain", "allowed"}, names(plan.Evict))
	blocked := byName(plan.Blocked)
	require.ElementsMatch(t, []string{"guarded", "bare", "scratch"}, names(plan.Blocked))
	assert.Equal(t, "guarded-pdb", blocked["guarded"].PDB)
	assert.Equal(t, "ReplicaSet/rs", blocked["guarded"].Owner)
	assert.Contains(t, blocked["bare"].Reason, "no controller")
	assert.Contains(t, blocked["scratch"].Reason, "local storage")
	assert.Empty(t, blocked["scratch"].PDB)
	require.Len(t, plan.Warnings, 1)
	assert.Contains(t, plan.Warnings[0], "default/agent")

	// The overrides move the hard blockers to the evictions.
	plan, err = f.core.DrainPreview(context.Background(), ref,
		DrainOptions{Force: true, DeleteEmptyDirData: true, DisableEviction: true})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"plain", "allowed", "guarded", "bare", "scratch"}, names(plan.Evict))
	assert.Equal(t, []string{"agent"}, names(plan.Blocked), "DaemonSet pods block unless ignored")

	_, err = f.core.DrainPreview(context.Background(), objRef("dev", "", "nodes", "", "missing"), DrainOptions{})
	assert.Equal(t, apierr.NotFound, codeOf(t, err))
	assert.Empty(t, f.audit.all(), "a preview is a read")
}

func TestDrainEvictsWithProgress(t *testing.T) {
	f := drainFixture(t, nodePod("a"), nodePod("b"))
	var mu sync.Mutex
	refused := false
	evicted := evictions(f, "prod", func(name string) bool {
		mu.Lock()
		defer mu.Unlock()
		if name != "b" || refused {
			return false
		}
		refused = true
		return true
	})
	ref := objRef("prod", "", "nodes", "", "n1")

	_, err := f.core.Drain(context.Background(), ref, DrainOptions{Confirm: "n"})
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	_, found, _ := unstructured.NestedBool(getDynamic(t, f, ref).Object, "spec", "unschedulable")
	assert.False(t, found, "an unconfirmed drain does not cordon")

	id, err := f.core.Drain(context.Background(), ref, DrainOptions{Confirm: "n1", GracePeriodSeconds: -1})
	require.NoError(t, err)
	lines, closed := sessionEnd(t, f, id)

	require.Nil(t, closed.Error)
	assert.ElementsMatch(t, []string{"a", "b"}, evicted())
	cordoned, _, _ := unstructured.NestedBool(getDynamic(t, f, ref).Object, "spec", "unschedulable")
	assert.True(t, cordoned)
	assert.Equal(t, "cordoned n1", lines[0])
	assert.Equal(t, "drained", lines[len(lines)-1])
	for _, want := range []string{"evicting default/a", "evicted default/a", "evicting default/b", "waiting for default/b", "evicted default/b"} {
		assert.Contains(t, lines, want)
	}
	entries := f.audit.all()
	require.Len(t, entries, 3) // the refused attempt, the start and the outcome
	for i, outcome := range []string{"start ", "completed "} {
		e := entries[i+1]
		assert.Equal(t, []string{"drain", "n1", "ok"}, []string{e.Verb, e.Name, e.Result})
		assert.True(t, strings.HasPrefix(e.Detail, outcome), e.Detail)
		assert.Contains(t, e.Detail, "gracePeriodSeconds=-1 timeout=5m0s")
	}
}

func TestDrainHardBlockerEvictsNothing(t *testing.T) {
	f := drainFixture(t, nodePod("a"), nodePod("bare", func(p *corev1.Pod) { p.OwnerReferences = nil }))
	evicted := evictions(f, "dev", nil)

	id, err := f.core.Drain(context.Background(), objRef("dev", "", "nodes", "", "n1"), DrainOptions{})
	require.NoError(t, err)
	_, closed := sessionEnd(t, f, id)

	require.NotNil(t, closed.Error)
	assert.Equal(t, apierr.Invalid, closed.Error.Code)
	assert.Contains(t, closed.Error.Message, "default/bare")
	assert.Empty(t, evicted())
	assertOutcome(t, f, "failed ", "invalid: invalid request")
}

func TestDrainStopsWhenClosedOrMadeReadOnly(t *testing.T) {
	for name, stop := range map[string]func(*fixture, string) error{
		"close": func(f *fixture, id string) error { return f.core.CloseSession(context.Background(), id) },
		"read-only": func(f *fixture, _ string) error {
			return f.core.SetClusterTags(context.Background(), "dev", config.ClusterTags{ReadOnly: true})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := drainFixture(t, nodePod("a"))
			evicted := evictions(f, "dev", func(string) bool { return true })
			ref := objRef("dev", "", "nodes", "", "n1")
			id, err := f.core.Drain(context.Background(), ref, DrainOptions{})
			require.NoError(t, err)
			require.Eventually(t, func() bool {
				return len(sessionLines(f, id)) > 1
			}, 5*time.Second, 5*time.Millisecond)

			require.NoError(t, stop(f, id))
			lines, closed := sessionEnd(t, f, id)

			assert.Nil(t, closed.Error)
			assert.NotContains(t, lines, "drained")
			assert.Empty(t, evicted())
			cordoned, _, _ := unstructured.NestedBool(getDynamic(t, f, ref).Object, "spec", "unschedulable")
			assert.True(t, cordoned, "the node stays cordoned")
			outcome := slices.IndexFunc(f.audit.all(), func(e audit.Entry) bool { return strings.HasPrefix(e.Detail, "cancelled ") })
			require.GreaterOrEqual(t, outcome, 0)
			assert.Equal(t, "conflict: drain cancelled", f.audit.all()[outcome].Error)
		})
	}
}

func TestDrainTimesOut(t *testing.T) {
	f := drainFixture(t, nodePod("a"))
	evictions(f, "dev", func(string) bool { return true })

	id, err := f.core.Drain(context.Background(), objRef("dev", "", "nodes", "", "n1"), DrainOptions{TimeoutSeconds: 1})
	require.NoError(t, err)
	_, closed := sessionEnd(t, f, id)

	require.NotNil(t, closed.Error)
	assert.Equal(t, apierr.Invalid, closed.Error.Code)
	assert.Equal(t, "drain timed out after 1s; node remains cordoned", closed.Error.Message)
	assertOutcome(t, f, "failed ", "invalid: drain timed out after 1s; node remains cordoned")
}

func assertOutcome(t *testing.T, f *fixture, outcome, auditErr string) {
	t.Helper()
	e := lastEntry(t, f)
	assert.True(t, strings.HasPrefix(e.Detail, outcome), e.Detail)
	assert.Equal(t, []string{"drain", "error", auditErr}, []string{e.Verb, e.Result, e.Error})
}

// failEvictions makes every eviction of cluster id fail with err.
func failEvictions(f *fixture, id string, err error) {
	f.clusters[id].kube.PrependReactor("create", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		return a.GetSubresource() == "eviction", nil, err
	})
}

func TestDrainEvictionErrorsKeepTheirCode(t *testing.T) {
	gr := schema.GroupResource{Resource: "pods"}
	for _, tt := range []struct {
		name string
		err  error
		code apierr.Code
	}{
		{"unauthorized", apierrors.NewUnauthorized("token expired"), apierr.AuthExpired},
		{"forbidden", apierrors.NewForbidden(gr, "a", errors.New("no eviction")), apierr.Forbidden},
		{"server error", apierrors.NewInternalError(errors.New("two budgets")), apierr.Internal},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := drainFixture(t, nodePod("a"))
			failEvictions(f, "dev", tt.err)

			id, err := f.core.Drain(context.Background(), objRef("dev", "", "nodes", "", "n1"), DrainOptions{})
			require.NoError(t, err)
			lines, closed := sessionEnd(t, f, id)

			require.NotNil(t, closed.Error)
			assert.Equal(t, tt.code, closed.Error.Code, closed.Error.Message)
			assert.True(t, slices.ContainsFunc(lines, func(l string) bool {
				return strings.HasPrefix(l, "error evicting default/a: ")
			}), "lines: %v", lines)
			for _, info := range f.core.clusters.List() {
				if info.ID == "dev" {
					assert.Equal(t, tt.code == apierr.AuthExpired, info.State == cluster.AuthExpired)
				}
			}
		})
	}
}

// A pod whose eviction failed or found it gone is not waited for any more.
func TestDrainProgressForgetsRefusedPods(t *testing.T) {
	var lines []string
	p := &drainProgress{
		line:     func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) },
		attempts: map[string]int{},
	}
	gr := schema.GroupResource{Resource: "pods"}
	for _, name := range []string{"busy", "broken", "gone"} {
		p.started(nodePod(name), true)
	}
	p.refused("default/busy", true, apierrors.NewTooManyRequests("budget", 1))
	p.refused("default/broken", true, apierrors.NewForbidden(gr, "broken", errors.New("no")))
	p.refused("default/gone", true, apierrors.NewNotFound(gr, "gone"))

	assert.Equal(t, map[string]int{"default/busy": 1}, p.attempts)
	assert.Contains(t, lines, "evicted default/gone")
	assert.True(t, apierrors.IsForbidden(p.cause()))
}

func TestDrainGracePeriod(t *testing.T) {
	for _, tt := range []struct {
		seconds int
		want    *int64
	}{{-1, nil}, {0, new(int64(0))}, {10, new(int64(10))}} {
		t.Run(fmt.Sprint(tt.seconds), func(t *testing.T) {
			f := drainFixture(t, nodePod("a"))
			evictions(f, "dev", nil)
			sent := make(chan *int64, 1)
			f.clusters["dev"].kube.PrependReactor("create", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
				if a.GetSubresource() == "eviction" {
					sent <- a.(k8stesting.CreateAction).GetObject().(*policyv1.Eviction).DeleteOptions.GracePeriodSeconds
				}
				return false, nil, nil
			})

			id, err := f.core.Drain(context.Background(), objRef("dev", "", "nodes", "", "n1"),
				DrainOptions{GracePeriodSeconds: tt.seconds})
			require.NoError(t, err)
			_, closed := sessionEnd(t, f, id)

			require.Nil(t, closed.Error)
			assert.Equal(t, tt.want, <-sent)
		})
	}
}

func TestDrainWithoutEvictionDeletes(t *testing.T) {
	f := drainFixture(t, nodePod("a"))
	evicted := evictions(f, "dev", nil)

	id, err := f.core.Drain(context.Background(), objRef("dev", "", "nodes", "", "n1"), DrainOptions{DisableEviction: true})
	require.NoError(t, err)
	lines, closed := sessionEnd(t, f, id)

	require.Nil(t, closed.Error)
	assert.Empty(t, evicted())
	assert.Contains(t, lines, "evicted default/a")
	assert.Equal(t, "drained", lines[len(lines)-1])
	_, err = f.clusters["dev"].kube.CoreV1().Pods("default").Get(context.Background(), "a", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err))
}

func TestDrainRefusesANegativeTimeout(t *testing.T) {
	f := drainFixture(t)
	_, err := f.core.Drain(context.Background(), objRef("dev", "", "nodes", "", "n1"), DrainOptions{TimeoutSeconds: -1})
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	assert.Empty(t, scaleActions(f, "dev"), "not cordoned")
}

func TestDrainDoesNotCordonWithoutASession(t *testing.T) {
	f := drainFixture(t)
	for range ops.MaxSessions {
		_, err := f.core.sessions.Start(f.core.ctx, "dev", "logs", func(ctx context.Context, _ *ops.Session) error {
			<-ctx.Done()
			return ctx.Err()
		})
		require.NoError(t, err)
	}
	_, err := f.core.Drain(context.Background(), objRef("dev", "", "nodes", "", "n1"), DrainOptions{})
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	assert.Empty(t, scaleActions(f, "dev"), "not cordoned")
}

func TestDrainFailureAfterCordonSaysSo(t *testing.T) {
	f := drainFixture(t, nodePod("a"))
	evicted := evictions(f, "dev", nil)
	// The cluster is tagged read-only while the cordon is in flight.
	f.clusters["dev"].dyn.PrependReactor("patch", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
		assert.NoError(t, f.core.SetClusterTags(context.Background(), "dev", config.ClusterTags{ReadOnly: true}))
		return false, nil, nil
	})

	_, err := f.core.Drain(context.Background(), objRef("dev", "", "nodes", "", "n1"), DrainOptions{})

	assert.Equal(t, apierr.Forbidden, codeOf(t, err))
	assert.Equal(t, "cluster is read-only; node n1 remains cordoned", msgOf(t, err))
	require.Eventually(t, func() bool { return f.core.sessions.Count() == 0 }, time.Second, 5*time.Millisecond)
	assert.Empty(t, evicted())
}

func TestDrainPreviewCountsDownBudgets(t *testing.T) {
	app := func(p *corev1.Pod) { p.Labels = map[string]string{"app": "web"} }
	f := drainFixture(t, nodePod("w1", app), nodePod("w2", app), nodePod("w3", app), nodePod("multi"))
	other := budget("multi", 5)
	other.Name = "multi-second"
	addKube(t, f, "dev", budget("web", 1), budget("multi", 5), other)

	plan, err := f.core.DrainPreview(context.Background(), objRef("dev", "", "nodes", "", "n1"), DrainOptions{})
	require.NoError(t, err)

	require.Len(t, plan.Evict, 1)
	require.Len(t, plan.Blocked, 3)
	for _, p := range plan.Blocked {
		assert.Equal(t, p.Name != "multi", p.Retryable, p.Name)
		assert.NotEmpty(t, p.PDB, p.Name)
	}
}

func TestDrainPreviewWithoutBudgetAccessWarns(t *testing.T) {
	f := drainFixture(t, nodePod("a"), nodePod("b"))
	f.clusters["dev"].kube.PrependReactor("list", "poddisruptionbudgets", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "policy", Resource: "poddisruptionbudgets"}, "", errors.New("no"))
	})

	plan, err := f.core.DrainPreview(context.Background(), objRef("dev", "", "nodes", "", "n1"), DrainOptions{})
	require.NoError(t, err)

	assert.Len(t, plan.Evict, 2)
	require.Len(t, plan.Warnings, 1)
	assert.Contains(t, plan.Warnings[0], "PodDisruptionBudgets in namespace default")
}
