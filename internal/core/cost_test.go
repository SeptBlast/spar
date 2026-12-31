package core

import (
	"context"
	"fmt"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	authv1 "k8s.io/api/authorization/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
)

var testCosts = config.Costs{CPUCoreHour: 0.04, MemoryGiBHour: 0.005, GPUHour: map[string]float64{"H100": 2.5}}

func setCosts(t *testing.T, f *fixture, costs config.Costs) {
	t.Helper()
	s, err := f.core.GetSettings(context.Background())
	require.NoError(t, err)
	s.Costs = costs
	require.NoError(t, f.core.SaveSettings(context.Background(), s))
}

func costPod(ns, name, node, gpus string, owner *metav1.OwnerReference) *corev1.Pod {
	req := rl("cpu", "500m", "memory", "2Gi")
	if gpus != "" {
		req["nvidia.com/gpu"] = rl("nvidia.com/gpu", gpus)["nvidia.com/gpu"]
	}
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: corev1.PodSpec{NodeName: node, Containers: []corev1.Container{{
			Name: "c", Resources: corev1.ResourceRequirements{Requests: req},
		}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	if owner != nil {
		p.OwnerReferences = []metav1.OwnerReference{*owner}
	}
	return p
}

func ownerRef(kind, name string) *metav1.OwnerReference {
	yes := true
	return &metav1.OwnerReference{Kind: kind, Name: name, Controller: &yes}
}

func costReplicaSet(ns, name, deployment string) *appsv1.ReplicaSet {
	return &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, OwnerReferences: []metav1.OwnerReference{*ownerRef("Deployment", deployment)}}}
}

func line0(t *testing.T, lines []CostLine) CostLine {
	t.Helper()
	require.Len(t, lines, 1)
	return lines[0]
}

func TestCost_Requests(t *testing.T) {
	f := newFixture(t)
	setCosts(t, f, testCosts)
	rs := ownerRef("ReplicaSet", "web-abc")
	seed(t, f.clusters["dev"],
		[]*corev1.Node{gpuNode("n1", "NVIDIA-H100-80GB-HBM3", "8", false, corev1.ConditionTrue)},
		[]*corev1.Pod{costPod("ml", "web-1", "n1", "1", rs), costPod("ml", "web-2", "n1", "1", rs)})
	seedKube(t, f, costReplicaSet("ml", "web-abc", "web"))

	sum, err := f.core.CostSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	assert.Equal(t, "USD", sum.Currency)
	assert.True(t, sum.Priced)
	w := line0(t, sum.Workloads)
	assert.Equal(t, "ml", w.Namespace)
	assert.Equal(t, "Deployment/web", w.Owner)
	assert.Equal(t, 2, w.Pods)
	assert.InDelta(t, 0.04, w.CPUHour, 1e-9)
	assert.InDelta(t, 0.02, w.MemoryHour, 1e-9)
	assert.InDelta(t, 5.0, w.GPUHour, 1e-9)
	assert.InDelta(t, 5.06, w.Total, 1e-9)
	assert.InDelta(t, 3693.8, w.Month, 1e-6)
	assert.False(t, w.DefaultGPU)
	n := line0(t, sum.Namespaces)
	assert.Equal(t, "ml", n.Namespace)
	assert.Empty(t, n.Owner)
	assert.InDelta(t, 5.06, n.Total, 1e-9)
	assert.Empty(t, sum.Unpriced)
}

func TestCost_PriceLookupOrder(t *testing.T) {
	f := newFixture(t)
	node := func(name, product string) *corev1.Node {
		return gpuNode(name, product, "8", false, corev1.ConditionTrue)
	}
	seed(t, f.clusters["dev"],
		[]*corev1.Node{node("n-h100", "NVIDIA-H100-80GB-HBM3"), node("n-h200", "NVIDIA-H200"), node("n-t4", "Tesla-T4")},
		[]*corev1.Pod{
			costPod("product", "a", "n-h100", "1", nil),
			costPod("family", "b", "n-h200", "2", nil),
			costPod("fallback", "c", "n-t4", "1", nil),
			costPod("pending", "d", "", "1", nil),
		})
	gpuOf := func(prices map[string]float64) (map[string]CostLine, []string) {
		setCosts(t, f, config.Costs{GPUHour: prices})
		sum, err := f.core.CostSummary(context.Background(), "dev", nil)
		require.NoError(t, err)
		out := map[string]CostLine{}
		for _, l := range sum.Namespaces {
			out[l.Namespace] = l
		}
		return out, sum.Unpriced
	}

	got, unpriced := gpuOf(map[string]float64{"h100": 3, "Hopper": 2, "default": 1})
	assert.InDelta(t, 3, got["product"].GPUHour, 1e-9, "product beats family")
	assert.InDelta(t, 4, got["family"].GPUHour, 1e-9, "family beats default")
	assert.InDelta(t, 1, got["fallback"].GPUHour, 1e-9)
	assert.InDelta(t, 1, got["pending"].GPUHour, 1e-9, "unscheduled GPUs use default")
	assert.False(t, got["product"].DefaultGPU)
	assert.False(t, got["family"].DefaultGPU)
	assert.True(t, got["fallback"].DefaultGPU)
	assert.True(t, got["pending"].DefaultGPU)
	assert.Empty(t, unpriced)

	got, unpriced = gpuOf(map[string]float64{"H100": 3})
	assert.InDelta(t, 0, got["fallback"].GPUHour, 1e-9)
	assert.False(t, got["fallback"].DefaultGPU)
	assert.Equal(t, []string{"NVIDIA-H200", "Tesla-T4", "nvidia.com/gpu"}, unpriced)
}

func TestCost_SkipsTerminalPods(t *testing.T) {
	f := newFixture(t)
	setCosts(t, f, testCosts)
	done, failed := costPod("a", "done", "", "", nil), costPod("a", "failed", "", "", nil)
	done.Status.Phase, failed.Status.Phase = corev1.PodSucceeded, corev1.PodFailed
	seed(t, f.clusters["dev"], nil, []*corev1.Pod{done, failed, costPod("a", "live", "", "", nil)})

	sum, err := f.core.CostSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	n := line0(t, sum.Namespaces)
	assert.Equal(t, 1, n.Pods)
	assert.InDelta(t, 0.03, n.Total, 1e-9)
}

func TestCost_OwnerResolution(t *testing.T) {
	f := newFixture(t)
	setCosts(t, f, testCosts)
	seed(t, f.clusters["dev"], nil, []*corev1.Pod{
		costPod("a", "dep", "", "", ownerRef("ReplicaSet", "web-1")),
		costPod("a", "rs", "", "", ownerRef("ReplicaSet", "lone")),
		costPod("a", "cron", "", "", ownerRef("Job", "nightly-1")),
		costPod("a", "job", "", "", ownerRef("Job", "once")),
		costPod("a", "sts", "", "", ownerRef("StatefulSet", "db")),
		costPod("a", "ds", "", "", ownerRef("DaemonSet", "agent")),
		costPod("a", "bare", "", "", nil),
	})
	seedKube(t, f,
		costReplicaSet("a", "web-1", "web"),
		&appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Namespace: "a", Name: "lone"}},
		&batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: "a", Name: "nightly-1", OwnerReferences: []metav1.OwnerReference{*ownerRef("CronJob", "nightly")}}},
		&batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: "a", Name: "once"}},
	)

	sum, err := f.core.CostSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	var owners []string
	for _, l := range sum.Workloads {
		owners = append(owners, l.Owner)
	}
	assert.ElementsMatch(t, []string{
		"Deployment/web", "ReplicaSet/lone", "CronJob/nightly", "Job/once", "StatefulSet/db", "DaemonSet/agent", "Pod/bare",
	}, owners)
	for _, a := range f.clusters["dev"].kube.Actions() {
		assert.False(t, a.GetVerb() == "get" && a.GetResource().Resource != "selfsubjectaccessreviews", "no per-pod reads: %v", a)
	}
}

func TestCost_RefusedOwnerListsKeepDirectOwner(t *testing.T) {
	for name, tc := range map[string]struct {
		prices  map[string]float64
		gpuHour float64
		notice  string
	}{
		"default":    {map[string]float64{"H100": 2.5, "default": 1}, 1, "No permission to list nodes: GPU types are unknown, so the default price is used"},
		"no default": {map[string]float64{"H100": 2.5}, 0, "No permission to list nodes: GPU types are unknown, so GPUs are not priced"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			setCosts(t, f, config.Costs{GPUHour: tc.prices})
			seed(t, f.clusters["dev"], nil, []*corev1.Pod{
				costPod("a", "dep", "n1", "1", ownerRef("ReplicaSet", "web-1")),
				costPod("a", "cron", "", "", ownerRef("Job", "nightly-1")),
			})
			fail(f, "list", "replicasets", forbidden("replicasets"))
			fail(f, "list", "jobs", forbidden("jobs"))
			fail(f, "list", "nodes", forbidden("nodes"))

			sum, err := f.core.CostSummary(context.Background(), "dev", nil)
			require.NoError(t, err)
			var owners []string
			for _, l := range sum.Workloads {
				owners = append(owners, l.Owner)
			}
			assert.ElementsMatch(t, []string{"ReplicaSet/web-1", "Job/nightly-1"}, owners)
			n := line0(t, sum.Namespaces)
			assert.InDelta(t, tc.gpuHour, n.GPUHour, 1e-9)
			assert.Equal(t, tc.gpuHour > 0, n.DefaultGPU)
			assert.Empty(t, sum.Unpriced, "the type is unknown, not unpriced")
			assert.Equal(t, []string{
				tc.notice,
				"No permission to list ReplicaSets: their pods are not grouped under their owners",
				"No permission to list Jobs: their pods are not grouped under their owners",
			}, sum.Notices)
		})
	}
}

func TestCost_ScopedUser(t *testing.T) {
	f := newFixture(t)
	setCosts(t, f, testCosts)
	seed(t, f.clusters["dev"], nil, []*corev1.Pod{
		costPod("team-a", "a", "", "", nil), costPod("team-b", "b", "", "", nil), costPod("secret", "s", "", "", nil),
	})
	f.clusters["dev"].kube.PrependReactor("create", "selfsubjectaccessreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		r := a.(k8stesting.CreateAction).GetObject().(*authv1.SelfSubjectAccessReview)
		ns := r.Spec.ResourceAttributes.Namespace
		r.Status.Allowed = ns == "team-a" || ns == "team-b"
		return true, r, nil
	})

	_, err := f.core.CostSummary(context.Background(), "dev", nil)
	assert.Equal(t, apierr.Forbidden, codeOf(t, err))
	sum, err := f.core.CostSummary(context.Background(), "dev", []string{"team-a"})
	require.NoError(t, err)
	assert.Equal(t, "team-a", line0(t, sum.Namespaces).Namespace)
	assert.Empty(t, sum.Notices)

	sum, err = f.core.CostSummary(context.Background(), "dev", []string{"team-a", "secret"})
	require.NoError(t, err)
	assert.Equal(t, "team-a", line0(t, sum.Namespaces).Namespace)
	assert.Equal(t, []string{"No permission to list pods in secret: left out"}, sum.Notices)
}

func TestCost_NamespaceWithoutPodsIsNamed(t *testing.T) {
	f := newFixture(t)
	setCosts(t, f, testCosts)
	seed(t, f.clusters["dev"], nil, []*corev1.Pod{costPod("team-a", "a", "", "", nil)})

	sum, err := f.core.CostSummary(context.Background(), "dev", []string{"typo", "team-a"})
	require.NoError(t, err)
	assert.Equal(t, []string{"No running or pending pods in typo"}, sum.Notices)
}

func TestCost_NoPricesReadsNothing(t *testing.T) {
	f := newFixture(t)
	before := len(f.clusters["dev"].kube.Actions())
	sum, err := f.core.CostSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	assert.False(t, sum.Priced)
	assert.Equal(t, "USD", sum.Currency)
	assert.Len(t, f.clusters["dev"].kube.Actions(), before)
}

func TestSaveSettingsCosts(t *testing.T) {
	ctx := context.Background()
	f := newFixtureWith(t, false)
	setCosts(t, f, config.Costs{Currency: "EUR", CPUCoreHour: 0.04, GPUHour: map[string]float64{"default": 2}})
	s, err := f.core.GetSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, config.Costs{Currency: "EUR", CPUCoreHour: 0.04, GPUHour: map[string]float64{"default": 2}}, s.Costs)

	for name, bad := range map[string]config.Costs{
		"negative cpu":    {CPUCoreHour: -1},
		"negative memory": {MemoryGiBHour: -0.1},
		"negative gpu":    {GPUHour: map[string]float64{"H100": -2}},
		"not a number":    {CPUCoreHour: math.NaN()},
		"blank gpu key":   {GPUHour: map[string]float64{" ": 1}},
	} {
		s.Costs = bad
		assert.Equal(t, apierr.Invalid, codeOf(t, f.core.SaveSettings(ctx, s)), name)
	}
}

func TestCost_GPUKeysMatchWholeTokens(t *testing.T) {
	gpuHour := func(t *testing.T, product string, prices map[string]float64) (float64, []string) {
		f := newFixture(t)
		setCosts(t, f, config.Costs{GPUHour: prices})
		seed(t, f.clusters["dev"],
			[]*corev1.Node{gpuNode("n1", product, "8", false, corev1.ConditionTrue)},
			[]*corev1.Pod{costPod("a", "a", "n1", "1", nil)})
		sum, err := f.core.CostSummary(context.Background(), "dev", nil)
		require.NoError(t, err)
		return line0(t, sum.Namespaces).GPUHour, sum.Unpriced
	}
	for name, tc := range map[string]struct {
		product string
		prices  map[string]float64
		want    float64
	}{
		"L40 is not L40S":           {"NVIDIA-L40S", map[string]float64{"L40": 7}, 0},
		"A10 is not A10G":           {"NVIDIA-A10G", map[string]float64{"A10": 7}, 0},
		"vendor alone is no price":  {"NVIDIA-H100-80GB-HBM3", map[string]float64{"NVIDIA": 1}, 0},
		"vendor does not beat H100": {"NVIDIA-H100-80GB-HBM3", map[string]float64{"NVIDIA": 1, "H100": 9}, 9},
		"more tokens win":           {"NVIDIA-H100-80GB-HBM3", map[string]float64{"H100 80GB": 3, "NVIDIA H100": 4, "H100-80GB-HBM3": 5}, 5},
		"MIG profile beats A100":    {"NVIDIA-A100-SXM4-40GB-MIG-1g.5gb", map[string]float64{"A100": 7, "NVIDIA A100": 6, "MIG-1g.5gb": 2}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			got, _ := gpuHour(t, tc.product, tc.prices)
			assert.InDelta(t, tc.want, got, 1e-9)
		})
	}
}

func TestCost_SameInputsSameTotals(t *testing.T) {
	f := newFixture(t)
	setCosts(t, f, config.Costs{CPUCoreHour: 0.1, MemoryGiBHour: 0.3})
	var pods []*corev1.Pod
	for i := range 40 {
		p := costPod("a", fmt.Sprintf("p%d", i), "", "", nil)
		p.Spec.Containers[0].Resources.Requests = rl("cpu", fmt.Sprintf("%dm", 1+i*7), "memory", fmt.Sprintf("%dMi", 3+i*11))
		pods = append(pods, p)
	}
	seed(t, f.clusters["dev"], nil, pods)

	first, err := f.core.CostSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	for range 20 {
		again, err := f.core.CostSummary(context.Background(), "dev", nil)
		require.NoError(t, err)
		require.Equal(t, first, again)
	}
}

func TestCost_HugeRequestsSaturate(t *testing.T) {
	f := newFixture(t)
	setCosts(t, f, config.Costs{CPUCoreHour: 1e6, MemoryGiBHour: 1e6, GPUHour: map[string]float64{"default": 1e6}})
	var pods []*corev1.Pod
	for _, name := range []string{"a", "b"} {
		p := costPod("a", name, "", "", nil)
		p.Spec.Containers[0].Resources.Requests = rl("cpu", "9E", "memory", "8Ei", "nvidia.com/gpu", "9E")
		pods = append(pods, p)
	}
	seed(t, f.clusters["dev"], nil, pods)

	sum, err := f.core.CostSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	n := line0(t, sum.Namespaces)
	for name, v := range map[string]float64{"cpu": n.CPUHour, "memory": n.MemoryHour, "gpu": n.GPUHour, "month": n.Month} {
		assert.Positive(t, v, name)
		assert.False(t, math.IsInf(v, 0), name)
	}
	assert.InDelta(t, float64(math.MaxInt64)*1e6, n.GPUHour, 1e12)
}

// setRawCosts stands for a hand-edited config.yaml, which SaveSettings never checked.
func setRawCosts(t *testing.T, f *fixture, costs config.Costs) {
	t.Helper()
	next := f.core.clusters.Config()
	next.Costs = &costs
	require.NoError(t, f.core.clusters.UpdateConfig(next, func(*config.Config) error { return nil }))
}

func TestCost_InvalidConfiguredPrices(t *testing.T) {
	for name, costs := range map[string]config.Costs{
		"negative":       {CPUCoreHour: -1},
		"too large":      {MemoryGiBHour: 1e7},
		"keys by casing": {GPUHour: map[string]float64{"H100": 1, "h100": 2}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			setRawCosts(t, f, costs)
			_, err := f.core.CostSummary(context.Background(), "dev", nil)
			assert.Equal(t, apierr.Invalid, codeOf(t, err))

			s, err := f.core.GetSettings(context.Background())
			require.NoError(t, err)
			assert.Equal(t, apierr.Invalid, codeOf(t, f.core.SaveSettings(context.Background(), s)))
		})
	}
}

func TestCost_MarksMIGRows(t *testing.T) {
	f := newFixture(t)
	setCosts(t, f, config.Costs{GPUHour: map[string]float64{"default": 1}})
	slice := costPod("mixed", "m", "", "", nil)
	slice.Spec.Containers[0].Resources.Requests = rl("nvidia.com/mig-1g.5gb", "1")
	seed(t, f.clusters["dev"],
		[]*corev1.Node{gpuNode("n-single", "NVIDIA-A100-SXM4-40GB-MIG-1g.5gb", "7", false, corev1.ConditionTrue)},
		[]*corev1.Pod{slice, costPod("single", "s", "n-single", "1", nil), costPod("whole", "w", "", "1", nil)})

	sum, err := f.core.CostSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	got := map[string]bool{}
	for _, l := range sum.Namespaces {
		got[l.Namespace] = l.MIG
	}
	assert.Equal(t, map[string]bool{"mixed": true, "single": true, "whole": false}, got)
}

func TestCost_OwnersBeyondTheUsualKinds(t *testing.T) {
	f := newFixture(t)
	setCosts(t, f, testCosts)
	seed(t, f.clusters["dev"], nil, []*corev1.Pod{
		costPod("a", "static", "n1", "", ownerRef("Node", "n1")),
		costPod("a", "rollout", "", "", ownerRef("ReplicaSet", "web-1")),
		costPod("a", "jobset", "", "", ownerRef("Job", "train-0")),
	})
	seedKube(t, f,
		&appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Namespace: "a", Name: "web-1", OwnerReferences: []metav1.OwnerReference{*ownerRef("Rollout", "web")}}},
		&batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: "a", Name: "train-0", OwnerReferences: []metav1.OwnerReference{*ownerRef("JobSet", "train")}}},
	)

	sum, err := f.core.CostSummary(context.Background(), "dev", nil)
	require.NoError(t, err)
	var owners []string
	for _, l := range sum.Workloads {
		owners = append(owners, l.Owner)
	}
	assert.ElementsMatch(t, []string{"Pod/static", "Rollout/web", "JobSet/train"}, owners)
}

func TestCost_MIGMarkOnlyOnWholeGPUPrices(t *testing.T) {
	for name, tc := range map[string]struct {
		prices  map[string]float64
		gpuHour float64
		mig     bool
	}{
		"priced by its profile": {map[string]float64{"A100": 7, "MIG-1g.5gb": 1}, 1, false},
		"priced as a whole GPU": {map[string]float64{"A100": 7}, 7, true},
		"not priced":            {map[string]float64{"H100": 9}, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			setCosts(t, f, config.Costs{GPUHour: tc.prices})
			seed(t, f.clusters["dev"],
				[]*corev1.Node{gpuNode("n1", "NVIDIA-A100-SXM4-40GB-MIG-1g.5gb", "7", false, corev1.ConditionTrue)},
				[]*corev1.Pod{costPod("a", "a", "n1", "1", nil)})

			sum, err := f.core.CostSummary(context.Background(), "dev", nil)
			require.NoError(t, err)
			n := line0(t, sum.Namespaces)
			assert.InDelta(t, tc.gpuHour, n.GPUHour, 1e-9)
			assert.Equal(t, tc.mig, n.MIG)
		})
	}
}
