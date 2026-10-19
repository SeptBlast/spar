package resources

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Accelerator describes the accelerator a node carries. Count is the physical
// GPU count; Allocatable is the allocatable amount of the node's accelerator
// resource (MIG slices summed for MIG nodes).
type Accelerator struct {
	Vendor      string `json:"vendor"`
	Family      string `json:"family"`
	Product     string `json:"product"`
	MemoryMiB   int64  `json:"memoryMiB"`
	MIG         bool   `json:"mig"`
	Resource    string `json:"resource"`
	Count       int64  `json:"count"`
	Allocatable int64  `json:"allocatable"`
}

// AcceleratorResource maps an extended resource name to its vendor.
type AcceleratorResource struct{ Vendor, Name string }

// AcceleratorResources is the single table of accelerator resource names
// (spec 4.9). Adding a vendor is one line. nvidia.com/mig-<profile> is matched
// by migPrefix and is not listed here.
var AcceleratorResources = []AcceleratorResource{
	{"nvidia", "nvidia.com/gpu"},
	{"amd", "amd.com/gpu"},
	{"intel", "gpu.intel.com/i915"},
	{"intel", "gpu.intel.com/xe"},
	{"habana", "habana.ai/gaudi"},
	{"google", "google.com/tpu"},
	{"aws", "aws.amazon.com/neuron"},
	{"aws", "aws.amazon.com/neuroncore"},
}

const migPrefix = "nvidia.com/mig-"

// Node labels that carry accelerator facts.
const (
	labelGFDFamilyNvidia = "nvidia.com/gpu.family"
	labelGFDFamilyAMD    = "amd.com/gpu.family"
	labelGPUCount        = "nvidia.com/gpu.count"
	labelGPUMemory       = "nvidia.com/gpu.memory"
)

// productLabels lists the product labels in lookup order.
var productLabels = []string{
	"nvidia.com/gpu.product",
	"amd.com/gpu.product-name",
	"cloud.google.com/gke-accelerator",
	"cloud.google.com/gke-tpu-accelerator",
}

// familyDisplay maps an explicit family label value to its display name.
var familyDisplay = map[string]string{
	"hopper":       "Hopper",
	"blackwell":    "Blackwell",
	"ampere":       "Ampere",
	"ada-lovelace": "Ada Lovelace",
	"turing":       "Turing",
	"volta":        "Volta",
	"cdna":         "CDNA",
}

// familyTable maps product substrings (lower case, spaces and underscores as
// hyphens) to a display family. First match wins.
var familyTable = []struct {
	Family  string
	Needles []string
}{
	{"Hopper", []string{"h100", "h200", "h800", "gh200"}},
	{"Blackwell", []string{"b100", "b200", "gb200"}},
	{"Ampere", []string{"a100", "a30", "a10", "a40", "a16"}},
	{"Ada Lovelace", []string{"l40s", "l40", "l4", "rtx-6000-ada"}},
	{"Turing", []string{"t4"}},
	{"Volta", []string{"v100"}},
	{"CDNA", []string{"mi300", "mi250", "mi210"}},
}

// IsAccelerator reports whether name is an accelerator resource, including
// every nvidia.com/mig-<profile>.
func IsAccelerator(name string) bool {
	_, ok := vendorOf(name)
	return ok
}

func vendorOf(name string) (string, bool) {
	if strings.HasPrefix(name, migPrefix) && len(name) > len(migPrefix) {
		return "nvidia", true
	}
	for _, r := range AcceleratorResources {
		if r.Name == name {
			return r.Vendor, true
		}
	}
	return "", false
}

// FamilyForProduct maps a product string to its family by case-insensitive
// substring match against the family table. It returns "" when none matches.
func FamilyForProduct(product string) string {
	p := strings.NewReplacer(" ", "-", "_", "-").Replace(strings.ToLower(product))
	for _, f := range familyTable {
		for _, n := range f.Needles {
			if strings.Contains(p, n) {
				return f.Family
			}
		}
	}
	return ""
}

var memoryTypeToken = regexp.MustCompile(`(?i)^(hbm\d*e?|pcie|sxm\d*)$`)

// shortProduct shortens a product label for display: NVIDIA-H100-80GB-HBM3
// becomes "H100 80GB".
func shortProduct(product string) string {
	p := strings.TrimSpace(product)
	for _, pre := range []string{"NVIDIA-", "NVIDIA "} {
		if strings.HasPrefix(strings.ToUpper(p), pre) {
			p = p[len(pre):]
			break
		}
	}
	var out []string
	for _, tok := range strings.FieldsFunc(p, func(r rune) bool { return r == '-' || r == '_' || r == ' ' }) {
		if !memoryTypeToken.MatchString(tok) {
			out = append(out, tok)
		}
	}
	return strings.Join(out, " ")
}

// nodeQuantities reads status.<field> as quantities.
func nodeQuantities(u *unstructured.Unstructured, field string) map[string]resource.Quantity {
	m, _, _ := unstructured.NestedMap(u.Object, "status", field)
	out := make(map[string]resource.Quantity, len(m))
	for k, v := range m {
		if q, err := resource.ParseQuantity(fmt.Sprint(v)); err == nil {
			out[k] = q
		}
	}
	return out
}

// NodeAccelerator returns the accelerator a node carries, or nil when it has
// no accelerator resource. Family precedence: explicit family label, product
// label via the family table, then "Unknown (<vendor>)".
func NodeAccelerator(u *unstructured.Unstructured) *Accelerator {
	capacity := nodeQuantities(u, "capacity")
	alloc := nodeQuantities(u, "allocatable")
	has := func(name string) bool {
		_, c := capacity[name]
		_, a := alloc[name]
		return c || a
	}

	var main, vendor string
	for _, r := range AcceleratorResources {
		if has(r.Name) {
			main, vendor = r.Name, r.Vendor
			break
		}
	}
	var migNames []string
	for _, m := range []map[string]resource.Quantity{capacity, alloc} {
		for name := range m {
			if strings.HasPrefix(name, migPrefix) && IsAccelerator(name) {
				migNames = append(migNames, name)
			}
		}
	}
	sort.Strings(migNames)
	migNames = dedupe(migNames)
	mig := false
	if main == "" && len(migNames) > 0 {
		main, vendor, mig = migNames[0], "nvidia", true
	}
	if main == "" {
		return nil
	}

	lbl := u.GetLabels()
	a := &Accelerator{Vendor: vendor, Resource: main, MIG: mig}
	for _, k := range productLabels {
		if v := lbl[k]; v != "" {
			a.Product = v
			break
		}
	}
	switch {
	case lbl[labelGFDFamilyNvidia] != "":
		a.Family = displayFamily(lbl[labelGFDFamilyNvidia])
	case lbl[labelGFDFamilyAMD] != "":
		a.Family = displayFamily(lbl[labelGFDFamilyAMD])
	case a.Product != "" && FamilyForProduct(a.Product) != "":
		a.Family = FamilyForProduct(a.Product)
	default:
		a.Family = "Unknown (" + vendor + ")"
	}
	if v, err := strconv.ParseInt(lbl[labelGPUMemory], 10, 64); err == nil {
		a.MemoryMiB = v
	}

	if mig {
		for _, n := range migNames {
			if q, ok := alloc[n]; ok {
				a.Allocatable += q.Value()
			}
		}
		a.Count, _ = strconv.ParseInt(lbl[labelGPUCount], 10, 64)
		return a
	}
	if q, ok := capacity[main]; ok {
		a.Count = q.Value()
	}
	if q, ok := alloc[main]; ok {
		a.Allocatable = q.Value()
	}
	return a
}

func dedupe(s []string) []string {
	out := s[:0]
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}

func displayFamily(label string) string {
	if d, ok := familyDisplay[strings.ToLower(label)]; ok {
		return d
	}
	return label
}

// nodeAcceleratorText is the Accelerator column: "<short product> · <family>".
func nodeAcceleratorText(u *unstructured.Unstructured) string {
	a := NodeAccelerator(u)
	if a == nil {
		return ""
	}
	if short := shortProduct(a.Product); short != "" {
		return short + " · " + a.Family
	}
	return a.Family
}

// nodeGPUsText is the GPUs column: allocatable/capacity of the accelerator
// resource (MIG slices summed for MIG nodes).
func nodeGPUsText(u *unstructured.Unstructured) string {
	a := NodeAccelerator(u)
	if a == nil {
		return ""
	}
	capacity := nodeQuantities(u, "capacity")
	var total, allocatable int64
	if a.MIG {
		for n, q := range capacity {
			if strings.HasPrefix(n, migPrefix) {
				total += q.Value()
			}
		}
		allocatable = a.Allocatable
	} else {
		total, allocatable = a.Count, a.Allocatable
	}
	return fmt.Sprintf("%d/%d", allocatable, total)
}

// podGPUsText is the Pod GPUs column: accelerator requests summed over
// containers, or the largest single init container if that is more (the
// scheduler's rule). A missing request falls back to the limit.
func podGPUsText(u *unstructured.Unstructured) string {
	sum := func(raw []any) int64 {
		var n int64
		for _, c := range raw {
			cm, _ := c.(map[string]any)
			n += containerAccelerators(cm)
		}
		return n
	}
	containers, _, _ := unstructured.NestedSlice(u.Object, "spec", "containers")
	total := sum(containers)
	inits, _, _ := unstructured.NestedSlice(u.Object, "spec", "initContainers")
	for _, c := range inits {
		cm, _ := c.(map[string]any)
		if n := containerAccelerators(cm); n > total {
			total = n
		}
	}
	if total == 0 {
		return ""
	}
	return strconv.FormatInt(total, 10)
}

func containerAccelerators(c map[string]any) int64 {
	reqs, _, _ := unstructured.NestedMap(c, "resources", "requests")
	lims, _, _ := unstructured.NestedMap(c, "resources", "limits")
	var n int64
	seen := map[string]bool{}
	for _, m := range []map[string]any{reqs, lims} {
		for name, v := range m {
			if seen[name] || !IsAccelerator(name) {
				continue
			}
			seen[name] = true
			if q, err := resource.ParseQuantity(fmt.Sprint(v)); err == nil {
				n += q.Value()
			}
		}
	}
	return n
}
