package resources

import (
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestNodeAcceleratorGFDFamilyLabelWins(t *testing.T) {
	a := NodeAccelerator(load(t, "node_b200_gfd.yaml"))
	require.NotNil(t, a)
	require.Equal(t, "nvidia", a.Vendor)
	require.Equal(t, "Blackwell", a.Family)
	require.Equal(t, "NVIDIA-B200", a.Product)
	require.Equal(t, "nvidia.com/gpu", a.Resource)
	require.EqualValues(t, 8, a.Count)
	require.EqualValues(t, 8, a.Allocatable)
}

func TestNodeAcceleratorFamilyLabelBeatsProduct(t *testing.T) {
	u := load(t, "node_l40s.yaml")
	u.SetLabels(map[string]string{"nvidia.com/gpu.product": "NVIDIA-L40S", "nvidia.com/gpu.family": "hopper"})
	require.Equal(t, "Hopper", NodeAccelerator(u).Family)
}

func TestNodeAcceleratorProductMapsFamily(t *testing.T) {
	h := NodeAccelerator(load(t, "node_h100.yaml"))
	require.Equal(t, "Hopper", h.Family)
	require.EqualValues(t, 81559, h.MemoryMiB)
	require.False(t, h.MIG)
	require.Equal(t, "Ada Lovelace", NodeAccelerator(load(t, "node_l40s.yaml")).Family)
}

func TestNodeAcceleratorMIGMixed(t *testing.T) {
	a := NodeAccelerator(load(t, "node_mig_mixed.yaml"))
	require.NotNil(t, a)
	require.True(t, a.MIG)
	require.EqualValues(t, 8, a.Count)
	require.Equal(t, "Ampere", a.Family)
	require.Equal(t, "nvidia.com/mig-1g.10gb", a.Resource)
}

func TestNodeAcceleratorAMD(t *testing.T) {
	a := NodeAccelerator(load(t, "node_amd_mi300.yaml"))
	require.NotNil(t, a)
	require.Equal(t, "amd", a.Vendor)
	require.Equal(t, "CDNA", a.Family)
	require.Equal(t, "amd.com/gpu", a.Resource)
}

func TestNodeAcceleratorVendorOnly(t *testing.T) {
	a := NodeAccelerator(load(t, "node_vendor_only.yaml"))
	require.NotNil(t, a)
	require.Equal(t, "Unknown (nvidia)", a.Family)
	require.Empty(t, a.Product)
	require.EqualValues(t, 2, a.Count)
}

func TestNodeAcceleratorNoneIsNil(t *testing.T) {
	u := &unstructured.Unstructured{Object: map[string]any{
		"kind": "Node", "metadata": map[string]any{"name": "cpu"},
		"status": map[string]any{"capacity": map[string]any{"cpu": "4"}},
	}}
	require.Nil(t, NodeAccelerator(u))
}

func TestFamilyForProduct(t *testing.T) {
	for in, want := range map[string]string{
		"NVIDIA-H100-80GB-HBM3": "Hopper", "nvidia-h200": "Hopper", "NVIDIA-GH200-480GB": "Hopper",
		"NVIDIA-B200": "Blackwell", "NVIDIA-GB200": "Blackwell",
		"NVIDIA-A100-SXM4-80GB": "Ampere", "NVIDIA-A10": "Ampere", "NVIDIA-A10G-x": "Ampere",
		"NVIDIA-L40S": "Ada Lovelace", "NVIDIA-L40": "Ada Lovelace", "NVIDIA-L4": "Ada Lovelace",
		"NVIDIA-RTX-6000-Ada-Generation": "Ada Lovelace",
		"Tesla-T4":                       "Turing", "nvidia-tesla-v100": "Volta",
		"AMD Instinct MI250X": "CDNA", "MI210": "CDNA",
		"NVIDIA-A800-80GB": "Ampere", "NVIDIA-A2": "Ampere", "NVIDIA-H20": "Hopper",
		"NVIDIA-B300": "Blackwell", "NVIDIA-GB300": "Blackwell", "NVIDIA RTX PRO 6000 Blackwell": "Blackwell",
		"AMD_Instinct_MI300X_OAM": "CDNA", "AMD Instinct MI325X": "CDNA", "AMD-MI355X": "CDNA",
		"nvidia-h100-80gb": "Hopper", "nvidia-l4": "Ada Lovelace", "nvidia-tesla-a100": "Ampere",
		"NVIDIA-Mystery": "",
	} {
		require.Equal(t, want, FamilyForProduct(in), in)
	}
}

func TestShortProduct(t *testing.T) {
	for in, want := range map[string]string{
		"NVIDIA-H100-80GB-HBM3":   "H100 80GB",
		"NVIDIA-L40S":             "L40S",
		"NVIDIA-B200":             "B200",
		"NVIDIA-A100-SXM4-80GB":   "A100 80GB",
		"NVIDIA-H100-PCIe":        "H100",
		"NVIDIA H100 SXM5 80GB":   "H100 80GB",
		"NVIDIA-H100-SXM":         "H100",
		"NVIDIA-H200-141GB-HBM3e": "H200 141GB",
		"":                        "",
	} {
		require.Equal(t, want, shortProduct(in), in)
	}
}

func TestIsAccelerator(t *testing.T) {
	for _, n := range []string{"nvidia.com/gpu", "nvidia.com/mig-3g.40gb", "amd.com/gpu", "google.com/tpu", "habana.ai/gaudi", "aws.amazon.com/neuroncore", "gpu.intel.com/xe"} {
		require.True(t, IsAccelerator(n), n)
	}
	for _, n := range []string{"cpu", "memory", "nvidia.com/gpu.count", "example.com/foo"} {
		require.False(t, IsAccelerator(n), n)
	}
}

func TestNodeColumnsAcceleratorAndGPUs(t *testing.T) {
	c := cells(t, schema.GroupKind{Kind: "Node"}, nil, load(t, "node_h100.yaml"))
	require.Equal(t, "H100 80GB · Hopper", c["Accelerator"])
	require.Equal(t, "8/8", c["GPUs"])
	c = cells(t, schema.GroupKind{Kind: "Node"}, nil, load(t, "node_l40s.yaml"))
	require.Equal(t, "L40S · Ada Lovelace", c["Accelerator"])
	c = cells(t, schema.GroupKind{Kind: "Node"}, nil, load(t, "node_b200_gfd.yaml"))
	require.Equal(t, "B200 · Blackwell", c["Accelerator"])
	c = cells(t, schema.GroupKind{Kind: "Node"}, nil, load(t, "node_vendor_only.yaml"))
	require.Equal(t, "Unknown (nvidia)", c["Accelerator"])
	c = cells(t, schema.GroupKind{Kind: "Node"}, nil, &unstructured.Unstructured{Object: map[string]any{"kind": "Node"}})
	require.Equal(t, "", c["Accelerator"])
	require.Equal(t, "", c["GPUs"])
}

func TestPodGPUsColumnSumsRequests(t *testing.T) {
	u := load(t, "pod_gpu.yaml")
	gk := schema.GroupKind{Kind: "Pod"}
	require.Equal(t, "3", cells(t, gk, nil, u)["GPUs"])

	require.NoError(t, unstructured.SetNestedSlice(u.Object, []any{map[string]any{
		"name": "init", "resources": map[string]any{"requests": map[string]any{"nvidia.com/gpu": "4"}},
	}}, "spec", "initContainers"))
	require.Equal(t, "4", cells(t, gk, nil, u)["GPUs"])

	u2 := &unstructured.Unstructured{Object: map[string]any{"kind": "Pod", "spec": map[string]any{"containers": []any{map[string]any{"name": "c"}}}}}
	require.Equal(t, "", cells(t, gk, nil, u2)["GPUs"])
}

func TestPodGPUsColumnKeepsMIGSlicesApart(t *testing.T) {
	gk := schema.GroupKind{Kind: "Pod"}
	pod := func(containers ...any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{"kind": "Pod", "spec": map[string]any{"containers": containers}}}
	}
	gpu := func(name string, n string) map[string]any {
		return map[string]any{"name": "c" + n, "resources": map[string]any{"requests": map[string]any{name: n}}}
	}
	require.Equal(t, "1 + 2 MIG", cells(t, gk, nil, pod(gpu("nvidia.com/gpu", "1"), gpu("nvidia.com/mig-1g.10gb", "2")))["GPUs"])
	require.Equal(t, "3 MIG", cells(t, gk, nil, pod(gpu("nvidia.com/mig-1g.10gb", "1"), gpu("nvidia.com/mig-3g.40gb", "2")))["GPUs"])
	require.Equal(t, "2", cells(t, gk, nil, pod(gpu("nvidia.com/gpu", "2")))["GPUs"])
}

func TestNodeAcceleratorUntrustedFamilyLabel(t *testing.T) {
	u := load(t, "node_amd_mi300.yaml")
	u.SetLabels(map[string]string{"amd.com/gpu.product-name": "AMD_Instinct_MI300X_OAM", "amd.com/gpu.family": "AI"})
	require.Equal(t, "CDNA", NodeAccelerator(u).Family)

	v := load(t, "node_vendor_only.yaml")
	v.SetLabels(map[string]string{"nvidia.com/gpu.family": "pascal"})
	require.Equal(t, "Pascal", NodeAccelerator(v).Family)
}

func TestNodeGPUsColumnMIGSuffix(t *testing.T) {
	c := cells(t, schema.GroupKind{Kind: "Node"}, nil, load(t, "node_mig_mixed.yaml"))
	require.Equal(t, "56/56 MIG", c["GPUs"])
}

func TestPodGPUsNativeSidecarsSum(t *testing.T) {
	u := load(t, "pod_gpu.yaml")
	require.NoError(t, unstructured.SetNestedSlice(u.Object, []any{
		map[string]any{"name": "sc", "restartPolicy": "Always", "resources": map[string]any{"requests": map[string]any{"nvidia.com/gpu": "2"}}},
		map[string]any{"name": "init", "resources": map[string]any{"requests": map[string]any{"nvidia.com/gpu": "4"}}},
	}, "spec", "initContainers"))
	// init 4 runs with the sidecar 2 = 6 beats containers 3 + sidecar 2 = 5
	gk := schema.GroupKind{Kind: "Pod"}
	require.Equal(t, "6", cells(t, gk, nil, u)["GPUs"])

	// sidecar declared AFTER the init container does not add to it
	require.NoError(t, unstructured.SetNestedSlice(u.Object, []any{
		map[string]any{"name": "init", "resources": map[string]any{"requests": map[string]any{"nvidia.com/gpu": "4"}}},
		map[string]any{"name": "sc", "restartPolicy": "Always", "resources": map[string]any{"requests": map[string]any{"nvidia.com/gpu": "2"}}},
	}, "spec", "initContainers"))
	require.Equal(t, "5", cells(t, gk, nil, u)["GPUs"])
	require.NoError(t, unstructured.SetNestedSlice(u.Object, []any{
		map[string]any{"name": "init", "resources": map[string]any{"requests": map[string]any{"nvidia.com/gpu": "6"}}},
		map[string]any{"name": "sc", "restartPolicy": "Always", "resources": map[string]any{"requests": map[string]any{"nvidia.com/gpu": "2"}}},
	}, "spec", "initContainers"))
	require.Equal(t, "6", cells(t, gk, nil, u)["GPUs"])
}

func TestNodeAcceleratorAMDAIFamilyWithoutProduct(t *testing.T) {
	u := load(t, "node_amd_mi300.yaml")
	u.SetLabels(map[string]string{"amd.com/gpu.family": "AI"})
	require.Equal(t, "CDNA", NodeAccelerator(u).Family)
}
