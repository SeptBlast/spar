package metrics

import (
	"strconv"
	"strings"
	"time"
)

// dcgmNames are one value's names in dcgm-exporter: the one used up to 4.8 and
// the one since 4.9.0, with what converts the new unit to the old one (percent,
// MiB, °C, W, XID code). Both are asked for.
var dcgmNames = map[string]struct{ old, renamed, convert string }{
	"util":   {"DCGM_FI_DEV_GPU_UTIL", "DCGM_FI_DEV_GPU_UTIL_RATIO", " * 100"},
	"fbUsed": {"DCGM_FI_DEV_FB_USED", "DCGM_FI_DEV_FB_USED_BYTES", " / 1048576"},
	"fbFree": {"DCGM_FI_DEV_FB_FREE", "DCGM_FI_DEV_FB_FREE_BYTES", " / 1048576"},
	"temp":   {"DCGM_FI_DEV_GPU_TEMP", "DCGM_FI_DEV_GPU_TEMP_CELSIUS", ""},
	"power":  {"DCGM_FI_DEV_POWER_USAGE", "DCGM_FI_DEV_BOARD_POWER_WATTS", ""},
	"xid":    {"DCGM_FI_DEV_XID_ERRORS", "DCGM_FI_DEV_XID_ERROR", ""},
}

var gpuPanels = map[string]string{"gpu-util": "util", "gpu-fb": "fbUsed", "gpu-temp": "temp", "gpu-power": "power"}

// dcgm is field's series under either name, narrowed to any of selectors.
func dcgm(field string, selectors ...string) string {
	n := dcgmNames[field]
	out := make([]string, 0, 2*len(selectors))
	for _, s := range selectors {
		out = append(out, n.old+s)
	}
	for _, s := range selectors {
		out = append(out, n.renamed+s+n.convert)
	}
	return strings.Join(out, " or ")
}

// GPUInstantPromQL is the current value of one field (util, fbUsed, fbFree,
// temp, power or xid) of every GPU.
func GPUInstantPromQL(field string) string { return dcgm(field, "") }

// GPUDetectPromQL counts the series that show a DCGM exporter: utilisation is
// missing on MIG, and a custom counters file may leave one of the two out.
var GPUDetectPromQL = "count(" + dcgm("util", "") + " or " + dcgm("temp", "") + ")"

// GPUXIDChangesPromQL counts the XID changes of each GPU over 24 hours, roughly.
// Its series are grouped by the GPU's UUID alone: newer exporters label them
// with the code, and with whatever runs on the GPU. changes() sees an error
// replacing another; an exporter that reports no series before a GPU's first
// error is covered by adding one where a non-zero series appears after an hour
// without any, so that a missed scrape is not taken for a new error.
var GPUXIDChangesPromQL = func() string {
	const by = "UUID, uuid, GPU_I_ID"
	last := "(max by (" + by + ") (" + dcgm("xid", "") + "))"
	n := dcgmNames["xid"]
	before := "(max by (" + by + ") (last_over_time(" + n.old + "[1h] offset 1m) or last_over_time(" + n.renamed + "[1h] offset 1m)))"
	part := func(name, expr string) string {
		return "label_replace(" + expr + `, "part", "` + name + `", "", "")`
	}
	return "sum by (" + by + ") (" + part("changes", "changes("+last+"[24h:1m])") + " or " +
		part("appeared", "present_over_time((("+last+" > 0) unless "+before+")[24h:1m])") + ")"
}()

// GPURangeSeriesPromQL names the GPU series of the last span, by the labels
// that can say which node they were from.
func GPURangeSeriesPromQL(span time.Duration) string {
	over := "[" + strconv.FormatInt(int64(span/time.Second), 10) + "s])"
	var all []string
	for _, field := range []string{"util", "temp"} {
		n := dcgmNames[field]
		all = append(all, "last_over_time("+n.old+over, "last_over_time("+n.renamed+over)
	}
	return "group by (node, kubernetes_node, Hostname, hostname, instance) (" + strings.Join(all, " or ") + ")"
}

// gpuRange is a GPU chart: one series per GPU or MIG instance. A pod's are
// found by its labels, which a scrape config that does not honour the
// exporter's renames exported_*; a node's by sel.GPUMatchers.
func gpuRange(target, field string, sel Selector) string {
	var selectors []string
	if target == "pod" {
		ns, pod := quote(sel.Namespace), quote(sel.Pod)
		selectors = []string{
			"{exported_namespace=" + ns + ",exported_pod=" + pod + "}",
			"{namespace=" + ns + ",pod=" + pod + `,exported_pod=""}`,
		}
	} else {
		matchers := sel.GPUMatchers
		if len(matchers) == 0 {
			matchers = []Matcher{{"node", sel.Node}}
		}
		for _, m := range matchers {
			selectors = append(selectors, "{"+m.Name+"="+quote(m.Value)+"}")
		}
	}
	q := "max by (gpu, GPU_I_ID) (" + dcgm(field, selectors...) + ")"
	if field == "fbUsed" {
		q += " * 1048576"
	}
	return q
}
