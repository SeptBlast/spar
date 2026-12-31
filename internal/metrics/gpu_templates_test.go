package metrics

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/apierr"
)

// dcgm-exporter 4.9.0 renamed its fields and changed utilisation to a ratio and
// memory to bytes; both names are asked for and converted to one unit.
func TestGPUInstantPromQL(t *testing.T) {
	for field, want := range map[string]string{
		"util":   `DCGM_FI_DEV_GPU_UTIL or DCGM_FI_DEV_GPU_UTIL_RATIO * 100`,
		"fbUsed": `DCGM_FI_DEV_FB_USED or DCGM_FI_DEV_FB_USED_BYTES / 1048576`,
		"fbFree": `DCGM_FI_DEV_FB_FREE or DCGM_FI_DEV_FB_FREE_BYTES / 1048576`,
		"temp":   `DCGM_FI_DEV_GPU_TEMP or DCGM_FI_DEV_GPU_TEMP_CELSIUS`,
		"power":  `DCGM_FI_DEV_POWER_USAGE or DCGM_FI_DEV_BOARD_POWER_WATTS`,
		"xid":    `DCGM_FI_DEV_XID_ERRORS or DCGM_FI_DEV_XID_ERROR`,
	} {
		assert.Equal(t, want, GPUInstantPromQL(field), field)
	}
}

// XID series are grouped by the GPU's UUID alone, so that no label of a
// workload, or of a restarted exporter, splits them.
func TestGPUXIDChangesPromQL(t *testing.T) {
	y := `(max by (UUID, uuid, GPU_I_ID) (DCGM_FI_DEV_XID_ERRORS or DCGM_FI_DEV_XID_ERROR))`
	before := `(max by (UUID, uuid, GPU_I_ID) (last_over_time(DCGM_FI_DEV_XID_ERRORS[1h] offset 1m) or last_over_time(DCGM_FI_DEV_XID_ERROR[1h] offset 1m)))`
	assert.Equal(t, `sum by (UUID, uuid, GPU_I_ID) (label_replace(changes(`+y+`[24h:1m]), "part", "changes", "", "") or `+
		`label_replace(present_over_time(((`+y+` > 0) unless `+before+`)[24h:1m]), "part", "appeared", "", ""))`, GPUXIDChangesPromQL)
}

// The query is evaluated by Prometheus's own engine where promtool is at hand.
func TestGPUXIDChangesPromQL_Promtool(t *testing.T) {
	promtool, err := exec.LookPath(cmp.Or(os.Getenv("PROMTOOL"), "promtool"))
	if err != nil {
		t.Skip("promtool is not installed; set PROMTOOL")
	}
	cases, err := os.ReadFile("testdata/dcgm_xid_promtool.yaml")
	require.NoError(t, err)
	file := filepath.Join(t.TempDir(), "xid.yaml")
	require.NoError(t, os.WriteFile(file, []byte(strings.ReplaceAll(string(cases), "QUERY", "'"+GPUXIDChangesPromQL+"'")), 0o600))
	out, err := exec.Command(promtool, "test", "rules", file).CombinedOutput() //nolint:gosec // the test's own file
	require.NoError(t, err, string(out))
}

func TestTemplates_GPU(t *testing.T) {
	got, err := PromQL("node", "gpu-util", Selector{Node: "n1", GPUMatchers: []Matcher{{"Hostname", "n1"}}}, time.Minute)
	require.NoError(t, err)
	assert.Equal(t, `max by (gpu, GPU_I_ID) (DCGM_FI_DEV_GPU_UTIL{Hostname="n1"} or DCGM_FI_DEV_GPU_UTIL_RATIO{Hostname="n1"} * 100)`, got)

	got, err = PromQL("node", "gpu-temp", Selector{Node: "n1", GPUMatchers: []Matcher{{"node", "n1"}, {"instance", "10.0.0.7:9400"}}}, time.Minute)
	require.NoError(t, err)
	assert.Equal(t, `max by (gpu, GPU_I_ID) (DCGM_FI_DEV_GPU_TEMP{node="n1"} or DCGM_FI_DEV_GPU_TEMP{instance="10.0.0.7:9400"} or DCGM_FI_DEV_GPU_TEMP_CELSIUS{node="n1"} or DCGM_FI_DEV_GPU_TEMP_CELSIUS{instance="10.0.0.7:9400"})`, got)

	got, err = PromQL("pod", "gpu-fb", Selector{Namespace: "ml", Pod: "train-0"}, time.Minute)
	require.NoError(t, err)
	a, b := `{exported_namespace="ml",exported_pod="train-0"}`, `{namespace="ml",pod="train-0",exported_pod=""}`
	assert.Equal(t, `max by (gpu, GPU_I_ID) (DCGM_FI_DEV_FB_USED`+a+` or DCGM_FI_DEV_FB_USED`+b+
		` or DCGM_FI_DEV_FB_USED_BYTES`+a+` / 1048576 or DCGM_FI_DEV_FB_USED_BYTES`+b+` / 1048576) * 1048576`, got)

	got, err = PromQL("node", "gpu-power", Selector{Node: "n1"}, time.Minute)
	require.NoError(t, err)
	assert.Contains(t, got, `DCGM_FI_DEV_POWER_USAGE{node="n1"}`)

	_, err = PromQL("container", "gpu-util", Selector{}, time.Minute)
	assert.Equal(t, apierr.Invalid, apierr.As(err).Code)
}

// Review Focus 2: a hostile name stays a literal.
func TestTemplates_GPUHostileNames(t *testing.T) {
	got, err := PromQL("pod", "gpu-util", Selector{Namespace: `a"}`, Pod: "p\\\n"}, time.Minute)
	require.NoError(t, err)
	a, b := `{exported_namespace="a\"}",exported_pod="p\\\n"}`, `{namespace="a\"}",pod="p\\\n",exported_pod=""}`
	assert.Equal(t, `max by (gpu, GPU_I_ID) (DCGM_FI_DEV_GPU_UTIL`+a+` or DCGM_FI_DEV_GPU_UTIL`+b+
		` or DCGM_FI_DEV_GPU_UTIL_RATIO`+a+` * 100 or DCGM_FI_DEV_GPU_UTIL_RATIO`+b+` * 100)`, got)
}

// A GPU chart's node is looked for over the whole range, under either name.
func TestGPURangeSeriesPromQL(t *testing.T) {
	assert.Equal(t, `group by (node, kubernetes_node, Hostname, hostname, instance) (`+
		`last_over_time(DCGM_FI_DEV_GPU_UTIL[3600s]) or last_over_time(DCGM_FI_DEV_GPU_UTIL_RATIO[3600s]) or `+
		`last_over_time(DCGM_FI_DEV_GPU_TEMP[3600s]) or last_over_time(DCGM_FI_DEV_GPU_TEMP_CELSIUS[3600s]))`,
		GPURangeSeriesPromQL(time.Hour))
}
