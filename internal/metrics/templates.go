package metrics

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/SeptBlast/spar/internal/apierr"
)

// Selector names what a chart is about. Each target uses the fields it needs.
// A node's series are found by Node, the kubelet's node label, or, with
// ByInstance because no series carries that label, by an instance that is the
// node's name (Prometheus's node discovery) or one of its kubelet's addresses.
type Selector struct {
	Namespace, Pod, Container, Node string
	ByInstance                      bool
	NodeIPs                         []string
	// GPUMatchers are the labels that put DCGM series on Node, for its GPU
	// charts; without any, the node label is asked for.
	GPUMatchers []Matcher
}

// Matcher is one label and the value it must have. Name is one of Spar's own
// label names, never input.
type Matcher struct{ Name, Value string }

// NodeProbePromQL counts the container series labelled as node's.
func NodeProbePromQL(node string) string {
	return "count(container_memory_working_set_bytes{node=" + quote(node) + "})"
}

// virtualInterfaces are the node interfaces that carry traffic already counted
// on a real one.
const virtualInterfaces = `lo|veth.*|cali.*|cni.*|cilium.*|flannel.*|lxc.*|docker.*|br-.*|virbr.*|vxlan.*|tunl.*|kube-.*|dummy.*|eni.*|gke.*|azv.*|nodelocaldns.*|ovs-.*|genev_sys.*|ovn.*`

// PromQL renders the fixed query of a (target, panel) pair; with
// NodeContainersPromQL it is the only way to ask Prometheus for a chart. Pods
// and containers are read from cAdvisor's series, nodes from its root cgroup.
// Every value of sel enters as a quoted literal. window is the rate window.
func PromQL(target, panel string, sel Selector, window time.Duration) (string, error) {
	w := "[" + minutes(window) + "]"
	pod := "namespace=" + quote(sel.Namespace) + ",pod=" + quote(sel.Pod)
	node := `id="/",` + nodeMatcher(sel)
	// Without the pod's own cgroup and its pause container.
	containers := "{" + pod + `,container!="",container!="POD"}`
	one := "{" + pod + ",container=" + quote(sel.Container) + "}"
	if field, ok := gpuPanels[panel]; ok && (target == "pod" || target == "node") {
		return gpuRange(target, field, sel), nil
	}
	switch target + "/" + panel {
	case "pod/cpu":
		return "sum by (container) (rate(container_cpu_usage_seconds_total" + containers + w + "))", nil
	case "pod/memory":
		return "sum by (container) (container_memory_working_set_bytes" + containers + ")", nil
	case "pod/network":
		return network("{"+pod+"}", w), nil
	case "pod/filesystem":
		return "sum by (container) (container_fs_usage_bytes" + containers + ")", nil
	case "container/cpu":
		return "sum by (container) (rate(container_cpu_usage_seconds_total" + one + w + "))", nil
	case "container/memory":
		return "sum by (container) (container_memory_working_set_bytes" + one + ")", nil
	case "node/cpu":
		return "sum(rate(container_cpu_usage_seconds_total{" + node + "}" + w + "))", nil
	case "node/memory":
		return "sum(container_memory_working_set_bytes{" + node + "})", nil
	case "node/network":
		return network("{"+node+`,interface!~"`+virtualInterfaces+`"}`, w), nil
	case "node/filesystem":
		// Real devices only: tmpfs and overlay mounts are not the node's disk.
		return "sum(container_fs_usage_bytes{" + node + `,device=~"/dev/.+"})`, nil
	}
	return "", apierr.New(apierr.Invalid, "there is no %q chart for a %q", panel, target)
}

// NodeContainersPromQL renders a node panel as the sum of the containers on the
// node, for a Prometheus that does not keep the node's root cgroup
// (kube-prometheus-stack drops every cgroup without a pod). There is none for
// the network: each host-network pod's series is the node's own traffic, so
// their sum counts it once per such pod, and no label tells them apart.
func NodeContainersPromQL(panel string, sel Selector, window time.Duration) (string, error) {
	w := "[" + minutes(window) + "]"
	node := nodeMatcher(sel)
	// Without the pod cgroups and pause containers, which repeat their usage.
	containers := "{" + node + `,container!="",container!="POD"}`
	switch panel {
	case "cpu":
		return "sum(rate(container_cpu_usage_seconds_total" + containers + w + "))", nil
	case "memory":
		return "sum(container_memory_working_set_bytes" + containers + ")", nil
	case "filesystem":
		return "sum(container_fs_usage_bytes" + containers + ")", nil
	}
	return "", apierr.New(apierr.Invalid, "there is no %q chart for a node's containers", panel)
}

// nodeMatcher selects a node's series by label, or by instance.
func nodeMatcher(sel Selector) string {
	if !sel.ByInstance {
		return "node=" + quote(sel.Node)
	}
	instance := regexp.QuoteMeta(sel.Node)
	if len(sel.NodeIPs) > 0 {
		hosts := make([]string, len(sel.NodeIPs))
		for i, ip := range sel.NodeIPs {
			if strings.Contains(ip, ":") {
				ip = "[" + ip + "]"
			}
			hosts[i] = regexp.QuoteMeta(ip)
		}
		host := strings.Join(hosts, "|")
		if len(hosts) > 1 {
			host = "(?:" + host + ")"
		}
		instance = "(?:" + instance + "|" + host + ":10250)"
	}
	return "instance=~" + quote(instance)
}

// network is the received and transmitted rates of selector, one series each,
// labelled by direction.
func network(selector, window string) string {
	direction := func(metric, name string) string {
		return "label_replace(sum(rate(" + metric + selector + window + `)),"direction","` + name + `","","")`
	}
	return direction("container_network_receive_bytes_total", "receive") + " or " +
		direction("container_network_transmit_bytes_total", "transmit")
}

// minutes writes a rate window, which is always whole minutes.
func minutes(d time.Duration) string { return strconv.FormatInt(int64(d/time.Minute), 10) + "m" }
