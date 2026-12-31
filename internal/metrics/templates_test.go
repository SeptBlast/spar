package metrics

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/apierr"
)

const podSel = `namespace="team-a",pod="web-0"`

func TestTemplates_Golden(t *testing.T) {
	sel := Selector{Namespace: "team-a", Pod: "web-0", Container: "app", Node: "n1"}
	const virtual = `interface!~"lo|veth.*|cali.*|cni.*|cilium.*|flannel.*|lxc.*|docker.*|br-.*|virbr.*|vxlan.*|tunl.*|kube-.*|dummy.*|eni.*|gke.*|azv.*|nodelocaldns.*|ovs-.*|genev_sys.*|ovn.*"`
	golden := func(w string) map[[2]string]string {
		return map[[2]string]string{
			{"pod", "cpu"}:    `sum by (container) (rate(container_cpu_usage_seconds_total{` + podSel + `,container!="",container!="POD"}[` + w + `]))`,
			{"pod", "memory"}: `sum by (container) (container_memory_working_set_bytes{` + podSel + `,container!="",container!="POD"})`,
			{"pod", "network"}: `label_replace(sum(rate(container_network_receive_bytes_total{` + podSel + `}[` + w + `])),"direction","receive","","")` +
				` or label_replace(sum(rate(container_network_transmit_bytes_total{` + podSel + `}[` + w + `])),"direction","transmit","","")`,
			{"pod", "filesystem"}:   `sum by (container) (container_fs_usage_bytes{` + podSel + `,container!="",container!="POD"})`,
			{"container", "cpu"}:    `sum by (container) (rate(container_cpu_usage_seconds_total{` + podSel + `,container="app"}[` + w + `]))`,
			{"container", "memory"}: `sum by (container) (container_memory_working_set_bytes{` + podSel + `,container="app"})`,
			{"node", "cpu"}:         `sum(rate(container_cpu_usage_seconds_total{id="/",node="n1"}[` + w + `]))`,
			{"node", "memory"}:      `sum(container_memory_working_set_bytes{id="/",node="n1"})`,
			{"node", "network"}: `label_replace(sum(rate(container_network_receive_bytes_total{id="/",node="n1",` + virtual + `}[` + w + `])),"direction","receive","","")` +
				` or label_replace(sum(rate(container_network_transmit_bytes_total{id="/",node="n1",` + virtual + `}[` + w + `])),"direction","transmit","","")`,
			{"node", "filesystem"}: `sum(container_fs_usage_bytes{id="/",node="n1",device=~"/dev/.+"})`,
		}
	}
	for w, window := range map[string]time.Duration{"2m": 2 * time.Minute, "168m": 168 * time.Minute} {
		for key, want := range golden(w) {
			got, err := PromQL(key[0], key[1], sel, window)
			require.NoError(t, err, "%v", key)
			assert.Equal(t, want, got, "%v", key)
		}
	}
}

// Review Focus 2: a hostile name stays one selector with a literal value.
func TestTemplates_HostileName(t *testing.T) {
	got, err := PromQL("pod", "memory", Selector{Namespace: "team-a", Pod: `x"} or vector(1) #`}, time.Minute)
	require.NoError(t, err)
	assert.Equal(t, `sum by (container) (container_memory_working_set_bytes{namespace="team-a",pod="x\"} or vector(1) #",container!="",container!="POD"})`, got)

	got, err = PromQL("container", "memory", Selector{Namespace: `n"} or up #`, Pod: "p", Container: "c\\\"}\n"}, time.Minute)
	require.NoError(t, err)
	assert.Equal(t, `sum by (container) (container_memory_working_set_bytes{namespace="n\"} or up #",pod="p",container="c\\\"}\n"})`, got)

	got, err = PromQL("node", "memory", Selector{Node: "a\\\"\n"}, time.Minute)
	require.NoError(t, err)
	assert.Equal(t, `sum(container_memory_working_set_bytes{id="/",node="a\\\"\n"})`, got)
}

// The fallback where the node's own cgroup is not collected.
func TestTemplates_NodeContainers(t *testing.T) {
	const own = `node="n1",container!="",container!="POD"`
	for panel, want := range map[string]string{
		"cpu":        `sum(rate(container_cpu_usage_seconds_total{` + own + `}[2m]))`,
		"memory":     `sum(container_memory_working_set_bytes{` + own + `})`,
		"filesystem": `sum(container_fs_usage_bytes{` + own + `})`,
	} {
		got, err := NodeContainersPromQL(panel, Selector{Node: "n1"}, 2*time.Minute)
		require.NoError(t, err, panel)
		assert.Equal(t, want, got, panel)
	}
	// Network is not summed: host-network pods repeat the node's traffic.
	for _, panel := range []string{"network", "gpu"} {
		_, err := NodeContainersPromQL(panel, Selector{Node: "n1"}, time.Minute)
		assert.Equal(t, apierr.Invalid, apierr.As(err).Code, panel)
	}
}

// Without a node label a node's series are those whose instance is its name
// (Prometheus's node discovery) or its kubelet's address.
func TestTemplates_NodeByInstance(t *testing.T) {
	for want, sel := range map[string]Selector{
		`instance=~"n1"`: {Node: "n1"},
		`instance=~"(?:n1|10\\.0\\.0\\.7:10250)"`: {Node: "n1", NodeIPs: []string{"10.0.0.7"}},
		`instance=~"(?:n1|\\[fd00::7\\]:10250)"`:  {Node: "n1", NodeIPs: []string{"fd00::7"}},
		`instance=~"(?:ip-10-0-0-7\\.ec2\\.internal|(?:10\\.0\\.0\\.7|\\[fd00::7\\]):10250)"`: {
			Node: "ip-10-0-0-7.ec2.internal", NodeIPs: []string{"10.0.0.7", "fd00::7"}},
		// Nothing a name or address holds can widen the match or end the literal.
		`instance=~"(?:n\\.\\*\"|a\\|\\.\\*\"\\}:10250)"`: {Node: `n.*"`, NodeIPs: []string{`a|.*"}`}},
	} {
		sel.ByInstance = true
		got, err := PromQL("node", "memory", sel, time.Minute)
		require.NoError(t, err)
		assert.Equal(t, `sum(container_memory_working_set_bytes{id="/",`+want+`})`, got)
		got, err = NodeContainersPromQL("memory", sel, time.Minute)
		require.NoError(t, err)
		assert.Equal(t, `sum(container_memory_working_set_bytes{`+want+`,container!="",container!="POD"})`, got)
	}
}

func TestTemplates_NodeProbe(t *testing.T) {
	assert.Equal(t, `count(container_memory_working_set_bytes{node="a\"}"})`, NodeProbePromQL(`a"}`))
}

func TestTemplates_UnknownPair(t *testing.T) {
	for _, pair := range [][2]string{{"container", "network"}, {"container", "filesystem"}, {"pod", "gpu"}, {"deployment", "cpu"}, {"", ""}} {
		_, err := PromQL(pair[0], pair[1], Selector{}, time.Minute)
		require.Error(t, err, "%v", pair)
		assert.Equal(t, apierr.Invalid, apierr.As(err).Code)
	}
}
