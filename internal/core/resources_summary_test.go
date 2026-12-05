package core

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

var nodeGVR = resources.GVR{Version: "v1", Resource: "nodes"}

func rl(kv ...string) corev1.ResourceList {
	l := corev1.ResourceList{}
	for i := 0; i < len(kv); i += 2 {
		l[corev1.ResourceName(kv[i])] = resource.MustParse(kv[i+1])
	}
	return l
}

func gpuNode(name, product string, gpus string, unschedulable bool, ready corev1.ConditionStatus) *corev1.Node {
	n := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"nvidia.com/gpu.product": product}},
		Spec:       corev1.NodeSpec{Unschedulable: unschedulable},
		Status: corev1.NodeStatus{
			Capacity:    rl("cpu", "64", "memory", "512Gi", "ephemeral-storage", "1Ti", "pods", "110", "nvidia.com/gpu", gpus),
			Allocatable: rl("cpu", "62", "memory", "500Gi", "ephemeral-storage", "900Gi", "pods", "110", "nvidia.com/gpu", gpus),
			Conditions:  []corev1.NodeCondition{{Type: corev1.NodeReady, Status: ready}},
		},
	}
	return n
}

func gpuPod(name, node string, phase corev1.PodPhase, cpu string, gpus string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: corev1.PodSpec{NodeName: node, Containers: []corev1.Container{{
			Name: "c",
			Resources: corev1.ResourceRequirements{
				Requests: rl("cpu", cpu, "nvidia.com/gpu", gpus),
				Limits:   rl("cpu", "2", "nvidia.com/gpu", gpus),
			},
		}}},
		Status: corev1.PodStatus{Phase: phase},
	}
}

// honourNodeNameSelector makes the fake clientset apply spec.nodeName field selectors.
func honourNodeNameSelector(fc *fakeCluster) {
	fc.kube.PrependReactor("list", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		la := a.(k8stesting.ListAction)
		sel := la.GetListRestrictions().Fields
		obj, err := fc.kube.Tracker().List(a.GetResource(), corev1.SchemeGroupVersion.WithKind("Pod"), a.GetNamespace())
		if err != nil {
			return true, nil, err
		}
		list := obj.(*corev1.PodList)
		out := &corev1.PodList{}
		for _, p := range list.Items {
			if sel.Matches(podFields{p}) {
				out.Items = append(out.Items, p)
			}
		}
		return true, out, nil
	})
}

type podFields struct{ corev1.Pod }

func (p podFields) Has(f string) bool { return f == "spec.nodeName" }
func (p podFields) Get(f string) string {
	if f == "spec.nodeName" {
		return p.Spec.NodeName
	}
	return ""
}

func seed(t *testing.T, fc *fakeCluster, nodes []*corev1.Node, pods []*corev1.Pod) {
	t.Helper()
	ctx := context.Background()
	for _, n := range nodes {
		_, err := fc.kube.CoreV1().Nodes().Create(ctx, n, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	for _, p := range pods {
		_, err := fc.kube.CoreV1().Pods(p.Namespace).Create(ctx, p, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	honourNodeNameSelector(fc)
}

func TestNodeResourcesIncludesGPUAfterEphemeralStorage(t *testing.T) {
	f := newFixture(t)
	seed(t, f.clusters["dev"],
		[]*corev1.Node{gpuNode("h1", "NVIDIA-H100-80GB-HBM3", "8", false, corev1.ConditionTrue)},
		[]*corev1.Pod{
			gpuPod("a", "h1", corev1.PodRunning, "4", "2"),
			gpuPod("b", "h1", corev1.PodRunning, "1", "1"),
			gpuPod("done", "h1", corev1.PodSucceeded, "30", "4"),
			gpuPod("failed", "h1", corev1.PodFailed, "30", "4"),
			gpuPod("elsewhere", "h2", corev1.PodRunning, "30", "4"),
		})
	sum, err := f.core.NodeResources(context.Background(), stream.ObjectRef{Cluster: "dev", GVR: nodeGVR, Name: "h1"})
	require.NoError(t, err)
	var names []string
	for _, l := range sum.Lines {
		names = append(names, l.Name)
	}
	require.Equal(t, []string{"cpu", "memory", "ephemeral-storage", "pods", "nvidia.com/gpu"}, names)
	gpu := sum.Lines[4]
	require.Equal(t, "8", gpu.Capacity)
	require.Equal(t, "8", gpu.Allocatable)
	require.Equal(t, "3", gpu.Requested)
	require.Equal(t, "3", gpu.Limits)
	require.InDelta(t, 3.0/8.0, gpu.RequestedFraction, 1e-9)
	cpu := sum.Lines[0]
	require.Equal(t, "5", cpu.Requested)
	require.Equal(t, "4", cpu.Limits)
	require.Equal(t, "2", sum.Lines[3].Requested)
	require.NotNil(t, sum.Accelerator)
	require.Equal(t, "Hopper", sum.Accelerator.Family)
}

func TestNodeResourcesFractionClampedAndZeroAllocatable(t *testing.T) {
	require.Equal(t, 0.0, fraction(resource.MustParse("3"), resource.MustParse("0")))
	require.Equal(t, 1.0, fraction(resource.MustParse("9"), resource.MustParse("3")))
}

func TestNodeResourcesErrorsAreAPIErrors(t *testing.T) {
	f := newFixture(t)
	_, err := f.core.NodeResources(context.Background(), stream.ObjectRef{Cluster: "dev", GVR: nodeGVR, Name: "missing"})
	require.Equal(t, "not_found", strings.ToLower(string(codeOf(t, err))))
}

func TestClusterSummaryGPUInventoryByFamily(t *testing.T) {
	f := newFixture(t)
	seed(t, f.clusters["dev"],
		[]*corev1.Node{
			gpuNode("h1", "NVIDIA-H100-80GB-HBM3", "8", false, corev1.ConditionTrue),
			gpuNode("h2", "NVIDIA-H100-80GB-HBM3", "8", true, corev1.ConditionTrue),
			gpuNode("l1", "NVIDIA-L40S", "4", false, corev1.ConditionTrue),
			gpuNode("h3", "NVIDIA-H100-80GB-HBM3", "8", false, corev1.ConditionFalse),
		},
		[]*corev1.Pod{
			gpuPod("a", "h1", corev1.PodRunning, "1", "2"),
			gpuPod("b", "h2", corev1.PodRunning, "1", "3"),
			gpuPod("c", "l1", corev1.PodRunning, "1", "1"),
			gpuPod("d", "l1", corev1.PodSucceeded, "1", "3"),
		})
	cs, err := f.core.ClusterSummary(context.Background(), "dev")
	require.NoError(t, err)
	require.Len(t, cs.GPUs, 2)
	var h, l GPUInventoryRow
	for _, r := range cs.GPUs {
		if r.Family == "Hopper" {
			h = r
		} else {
			l = r
		}
	}
	require.Equal(t, GPUInventoryRow{Vendor: "nvidia", Family: "Hopper", Product: "NVIDIA-H100-80GB-HBM3", Unit: "gpu",
		Nodes: 3, GPUs: 24, Allocatable: 24, Requested: 5, Free: 6, NotReady: 1, Cordoned: 1}, h)
	require.Equal(t, GPUInventoryRow{Vendor: "nvidia", Family: "Ada Lovelace", Product: "NVIDIA-L40S", Unit: "gpu",
		Nodes: 1, GPUs: 4, Allocatable: 4, Requested: 1, Free: 3}, l)
	require.Equal(t, "cpu", cs.Totals[0].Name)
	require.Equal(t, "nvidia.com/gpu", cs.Totals[4].Name)
	require.Equal(t, "28", cs.Totals[4].Capacity)
	require.Equal(t, "6", cs.Totals[4].Requested)
}

func migNode(name, gpus, slices string) *corev1.Node {
	n := gpuNode(name, "NVIDIA-H100-80GB-HBM3", "0", false, corev1.ConditionTrue)
	delete(n.Status.Capacity, "nvidia.com/gpu")
	delete(n.Status.Allocatable, "nvidia.com/gpu")
	n.Status.Capacity["nvidia.com/mig-1g.10gb"] = resource.MustParse(slices)
	n.Status.Allocatable["nvidia.com/mig-1g.10gb"] = resource.MustParse(slices)
	n.Labels["nvidia.com/gpu.count"] = gpus
	return n
}

func TestClusterSummarySeparatesMIGFromWholeGPU(t *testing.T) {
	f := newFixture(t)
	mp := gpuPod("m", "mig1", corev1.PodRunning, "1", "0")
	mp.Spec.Containers[0].Resources.Requests = rl("nvidia.com/mig-1g.10gb", "5")
	mp.Spec.Containers[0].Resources.Limits = rl("nvidia.com/mig-1g.10gb", "5")
	seed(t, f.clusters["dev"],
		[]*corev1.Node{
			gpuNode("h1", "NVIDIA-H100-80GB-HBM3", "8", false, corev1.ConditionTrue),
			migNode("mig1", "8", "56"),
		},
		[]*corev1.Pod{gpuPod("a", "h1", corev1.PodRunning, "1", "2"), mp})
	cs, err := f.core.ClusterSummary(context.Background(), "dev")
	require.NoError(t, err)
	require.Len(t, cs.GPUs, 2)
	var whole, mig GPUInventoryRow
	for _, r := range cs.GPUs {
		if r.MIG {
			mig = r
		} else {
			whole = r
		}
	}
	require.Equal(t, GPUInventoryRow{Vendor: "nvidia", Family: "Hopper", Product: "NVIDIA-H100-80GB-HBM3", Unit: "gpu",
		Nodes: 1, GPUs: 8, Allocatable: 8, Requested: 2, Free: 6}, whole)
	require.Equal(t, GPUInventoryRow{Vendor: "nvidia", Family: "Hopper", Product: "NVIDIA-H100-80GB-HBM3", MIG: true, Unit: "mig-slice",
		Nodes: 1, GPUs: 8, Allocatable: 56, Requested: 5, Free: 51}, mig)
}

func TestClusterSummaryPagesPodList(t *testing.T) {
	f := newFixture(t)
	seed(t, f.clusters["dev"],
		[]*corev1.Node{gpuNode("h1", "NVIDIA-H100-80GB-HBM3", "8", false, corev1.ConditionTrue)}, nil)
	var mu sync.Mutex
	var limits []int64
	var conts []string
	f.clusters["dev"].kube.PrependReactor("list", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		la := a.(k8stesting.ListActionImpl)
		mu.Lock()
		defer mu.Unlock()
		limits = append(limits, la.ListOptions.Limit)
		conts = append(conts, la.ListOptions.Continue)
		if la.ListOptions.Continue == "" {
			l := &corev1.PodList{Items: []corev1.Pod{*gpuPod("a", "h1", corev1.PodRunning, "1", "2")}}
			l.Continue = "next"
			return true, l, nil
		}
		return true, &corev1.PodList{Items: []corev1.Pod{*gpuPod("b", "h1", corev1.PodRunning, "1", "1")}}, nil
	})
	cs, err := f.core.ClusterSummary(context.Background(), "dev")
	require.NoError(t, err)
	require.Equal(t, []int64{500, 500}, limits)
	require.Equal(t, []string{"", "next"}, conts)
	require.EqualValues(t, 3, cs.GPUs[0].Requested)
}

func TestNodeResourcesNativeSidecarSumsWithContainers(t *testing.T) {
	f := newFixture(t)
	p := gpuPod("a", "h1", corev1.PodRunning, "1", "2")
	always := corev1.ContainerRestartPolicyAlways
	p.Spec.InitContainers = []corev1.Container{
		{Name: "sc", RestartPolicy: &always, Resources: corev1.ResourceRequirements{Requests: rl("nvidia.com/gpu", "2")}},
		{Name: "i", Resources: corev1.ResourceRequirements{Requests: rl("nvidia.com/gpu", "3")}},
	}
	seed(t, f.clusters["dev"], []*corev1.Node{gpuNode("h1", "NVIDIA-H100-80GB-HBM3", "8", false, corev1.ConditionTrue)}, []*corev1.Pod{p})
	sum, err := f.core.NodeResources(context.Background(), stream.ObjectRef{Cluster: "dev", GVR: nodeGVR, Name: "h1"})
	require.NoError(t, err)
	require.Equal(t, "5", sum.Lines[4].Requested) // init 3 + sidecar 2 beats containers 2 + sidecar 2
}
