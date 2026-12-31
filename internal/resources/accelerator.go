package resources

import (
	"fmt"
	"regexp"
	"slices"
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

// familyTable maps product needles to a display family. A needle is one or
// more whitespace-separated tokens matched against whole tokens of the
// product (split on non-alphanumerics); one trailing letter on a token is
// tolerated (A10G, MI300X). First match wins.
var familyTable = []struct {
	Family  string
	Needles []string
}{
	{"Hopper", []string{"h100", "h200", "h800", "h20", "gh200"}},
	{"Blackwell", []string{"b100", "b200", "b300", "gb200", "gb300", "rtx pro 6000"}},
	{"Ampere", []string{"a100", "a800", "a30", "a10", "a40", "a16", "a2"}},
	{"Ada Lovelace", []string{"l40s", "l40", "l4", "rtx 6000 ada"}},
	{"Turing", []string{"t4"}},
	{"Volta", []string{"v100"}},
	{"CDNA", []string{"mi300", "mi325", "mi355", "mi250", "mi210"}},
}

func productTokens(product string) []string {
	return strings.FieldsFunc(strings.ToLower(product), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
}

func tokenMatches(tok, needle string) bool {
	if tok == needle {
		return true
	}
	if len(tok) == len(needle)+1 && strings.HasPrefix(tok, needle) {
		c := tok[len(tok)-1]
		return c >= 'a' && c <= 'z'
	}
	return false
}

func containsNeedle(tokens []string, needle string) bool {
	parts := strings.Fields(needle)
	for i := 0; i+len(parts) <= len(tokens); i++ {
		ok := true
		for j, p := range parts {
			if !tokenMatches(tokens[i+j], p) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// ProductMatch is how many tokens of key name product: all of them when they
// appear in product as a run of whole tokens ("H100" in
// "NVIDIA-H100-80GB-HBM3", but not "L40" in "NVIDIA-L40S"), else 0. A key of
// vendor names alone ("NVIDIA") names no product.
func ProductMatch(product, key string) int {
	want, have := productTokens(key), productTokens(product)
	if !slices.ContainsFunc(want, func(t string) bool { return !isVendor(t) }) {
		return 0
	}
	for i := 0; i+len(want) <= len(have); i++ {
		if slices.Equal(have[i:i+len(want)], want) {
			return len(want)
		}
	}
	return 0
}

func isVendor(name string) bool {
	return slices.ContainsFunc(AcceleratorResources, func(r AcceleratorResource) bool { return r.Vendor == name })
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

// FamilyForProduct maps a product string to its family by whole-token,
// case-insensitive match against the family table. It returns "" when none
// matches.
func FamilyForProduct(product string) string {
	toks := productTokens(product)
	for _, f := range familyTable {
		for _, n := range f.Needles {
			if containsNeedle(toks, n) {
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
	raw := lbl[labelGFDFamilyNvidia]
	if raw == "" {
		raw = lbl[labelGFDFamilyAMD]
	}
	known, trusted := familyDisplay[strings.ToLower(raw)]
	if !trusted && vendor == "amd" && strings.EqualFold(raw, "AI") {
		// AMD's labeller reports AI for Instinct (CDNA) parts.
		known, trusted = "CDNA", true
	}
	switch {
	case trusted:
		a.Family = known
	case a.Product != "" && FamilyForProduct(a.Product) != "":
		a.Family = FamilyForProduct(a.Product)
	case raw != "":
		a.Family = titleCase(raw)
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

// titleCase is the last resort for an unrecognised family label.
func titleCase(label string) string {
	words := strings.FieldsFunc(label, func(r rune) bool { return r == '-' || r == '_' || r == ' ' })
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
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
	out := fmt.Sprintf("%d/%d", allocatable, total)
	if a.MIG {
		out += " MIG"
	}
	return out
}

// podGPUsText is the Pod GPUs column: whole accelerators, then MIG slices
// as a suffix ("1 + 2 MIG", "3 MIG"), each by the scheduler's rule (see
// podAccelerators). A missing request falls back to the limit.
func podGPUsText(u *unstructured.Unstructured) string {
	whole := podAccelerators(u, false)
	mig := podAccelerators(u, true)
	switch {
	case mig == 0 && whole == 0:
		return ""
	case mig == 0:
		return strconv.FormatInt(whole, 10)
	case whole == 0:
		return strconv.FormatInt(mig, 10) + " MIG"
	}
	return fmt.Sprintf("%d + %d MIG", whole, mig)
}

// podAccelerators sums accelerator requests (MIG slices only, or every other
// accelerator) over containers, or the largest single init container if
// that is more (the scheduler's rule).
func podAccelerators(u *unstructured.Unstructured, mig bool) int64 {
	containers, _, _ := unstructured.NestedSlice(u.Object, "spec", "containers")
	inits, _, _ := unstructured.NestedSlice(u.Object, "spec", "initContainers")
	var regular, sidecars, peak int64
	for _, c := range containers {
		cm, _ := c.(map[string]any)
		regular += containerAccelerators(cm, mig)
	}
	// Scheduler rule: max(regular + all sidecars, each regular init + the
	// sidecars declared before it).
	for _, c := range inits {
		cm, _ := c.(map[string]any)
		n := containerAccelerators(cm, mig)
		if rp, _ := cm["restartPolicy"].(string); rp == "Always" {
			sidecars += n
		} else if n+sidecars > peak {
			peak = n + sidecars
		}
	}
	total := regular + sidecars
	if peak > total {
		total = peak
	}
	return total
}

func containerAccelerators(c map[string]any, mig bool) int64 {
	reqs, _, _ := unstructured.NestedMap(c, "resources", "requests")
	lims, _, _ := unstructured.NestedMap(c, "resources", "limits")
	var n int64
	seen := map[string]bool{}
	for _, m := range []map[string]any{reqs, lims} {
		for name, v := range m {
			if seen[name] || !IsAccelerator(name) || strings.HasPrefix(name, migPrefix) != mig {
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
