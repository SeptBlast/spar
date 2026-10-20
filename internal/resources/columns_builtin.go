package resources

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// now is the clock used for running-duration cells; tests pin it.
var now = time.Now

const (
	tString = "string"
	tInt    = "integer"
	tDate   = "date"
)

func col(name, typ string, v func(*unstructured.Unstructured) string) ColumnDef {
	return ColumnDef{Header: ColumnHeader{Name: name, Type: typ}, Value: v}
}

// field renders a scalar at path ("" if absent).
func field(path ...string) func(*unstructured.Unstructured) string {
	return func(u *unstructured.Unstructured) string {
		v, ok, _ := unstructured.NestedFieldNoCopy(u.Object, path...)
		if !ok || v == nil {
			return ""
		}
		return fmt.Sprint(v)
	}
}

func count(path ...string) func(*unstructured.Unstructured) string {
	return func(u *unstructured.Unstructured) string {
		v, _, _ := unstructured.NestedInt64(u.Object, path...)
		return strconv.FormatInt(v, 10)
	}
}

func ratio(f func(*unstructured.Unstructured) (int64, int64)) func(*unstructured.Unstructured) string {
	return func(u *unstructured.Unstructured) string {
		a, b := f(u)
		return fmt.Sprintf("%d/%d", a, b)
	}
}

var builtinColumns = map[schema.GroupKind][]ColumnDef{
	{Kind: "Pod"}: {
		col("Ready", tString, ratio(func(u *unstructured.Unstructured) (int64, int64) {
			r, t := podReady(u)
			return int64(r), int64(t)
		})),
		col("Status", tString, PodPhaseText),
		col("Restarts", tInt, func(u *unstructured.Unstructured) string {
			statuses, _, _ := unstructured.NestedSlice(u.Object, "status", "containerStatuses")
			var n int64
			for _, raw := range statuses {
				cs, _ := raw.(map[string]any)
				n += toInt(cs["restartCount"])
			}
			return strconv.FormatInt(n, 10)
		}),
		col("GPUs", tString, podGPUsText),
		col("Node", tString, field("spec", "nodeName")),
		col("QoS", tString, field("status", "qosClass")),
		col("Controlled By", tString, controlledByText),
	},
	{Group: "apps", Kind: "Deployment"}: {
		col("Ready", tString, ratio(workloadReady)),
		col("Up-to-date", tInt, count("status", "updatedReplicas")),
		col("Available", tInt, count("status", "availableReplicas")),
	},
	{Group: "apps", Kind: "StatefulSet"}: {
		col("Ready", tString, ratio(workloadReady)),
	},
	{Group: "apps", Kind: "DaemonSet"}: {
		col("Desired", tInt, count("status", "desiredNumberScheduled")),
		col("Current", tInt, count("status", "currentNumberScheduled")),
		col("Ready", tInt, count("status", "numberReady")),
	},
	{Group: "apps", Kind: "ReplicaSet"}: {
		col("Desired", tInt, count("spec", "replicas")),
		col("Current", tInt, count("status", "replicas")),
		col("Ready", tInt, count("status", "readyReplicas")),
	},
	{Group: "batch", Kind: "Job"}: {
		col("Completions", tString, func(u *unstructured.Unstructured) string {
			done, _, _ := unstructured.NestedInt64(u.Object, "status", "succeeded")
			want := "1"
			if c, ok, _ := unstructured.NestedInt64(u.Object, "spec", "completions"); ok {
				want = strconv.FormatInt(c, 10)
			}
			return fmt.Sprintf("%d/%s", done, want)
		}),
		col("Duration", tString, jobDuration),
	},
	{Group: "batch", Kind: "CronJob"}: {
		col("Schedule", tString, field("spec", "schedule")),
		col("Suspend", tString, field("spec", "suspend")),
		col("Active", tInt, func(u *unstructured.Unstructured) string {
			a, _, _ := unstructured.NestedSlice(u.Object, "status", "active")
			return strconv.Itoa(len(a))
		}),
		col("Last Schedule", tDate, field("status", "lastScheduleTime")),
	},
	{Kind: "Service"}: {
		col("Type", tString, field("spec", "type")),
		col("Cluster-IP", tString, field("spec", "clusterIP")),
		col("Ports", tString, servicePorts),
	},
	{Group: "networking.k8s.io", Kind: "Ingress"}: {
		col("Class", tString, field("spec", "ingressClassName")),
		col("Hosts", tString, func(u *unstructured.Unstructured) string {
			rules, _, _ := unstructured.NestedSlice(u.Object, "spec", "rules")
			var hosts []string
			for _, r := range rules {
				if m, ok := r.(map[string]any); ok {
					if h, _ := m["host"].(string); h != "" {
						hosts = append(hosts, h)
					}
				}
			}
			return strings.Join(hosts, ",")
		}),
	},
	{Kind: "ConfigMap"}: {
		col("Data", tInt, func(u *unstructured.Unstructured) string {
			d, _, _ := unstructured.NestedMap(u.Object, "data")
			b, _, _ := unstructured.NestedMap(u.Object, "binaryData")
			return strconv.Itoa(len(d) + len(b))
		}),
	},
	{Kind: "Node"}: {
		col("Status", tString, nodeStatusText),
		col("Roles", tString, nodeRoles),
		col("Version", tString, field("status", "nodeInfo", "kubeletVersion")),
		col("Accelerator", tString, nodeAcceleratorText),
		col("GPUs", tString, nodeGPUsText),
	},
	{Kind: "Namespace"}: {
		col("Status", tString, field("status", "phase")),
	},
	{Kind: "PersistentVolumeClaim"}: {
		col("Status", tString, field("status", "phase")),
		col("Volume", tString, field("spec", "volumeName")),
		col("Capacity", tString, field("status", "capacity", "storage")),
		col("StorageClass", tString, field("spec", "storageClassName")),
	},
	{Kind: "PersistentVolume"}: {
		col("Capacity", tString, field("spec", "capacity", "storage")),
		col("Status", tString, field("status", "phase")),
		col("Claim", tString, func(u *unstructured.Unstructured) string {
			ns, _, _ := unstructured.NestedString(u.Object, "spec", "claimRef", "namespace")
			n, _, _ := unstructured.NestedString(u.Object, "spec", "claimRef", "name")
			if n == "" {
				return ""
			}
			return ns + "/" + n
		}),
		col("StorageClass", tString, field("spec", "storageClassName")),
	},
	{Kind: "Event"}: {
		col("Type", tString, field("type")),
		col("Reason", tString, field("reason")),
		col("Object", tString, func(u *unstructured.Unstructured) string {
			k, _, _ := unstructured.NestedString(u.Object, "involvedObject", "kind")
			n, _, _ := unstructured.NestedString(u.Object, "involvedObject", "name")
			if n == "" {
				return ""
			}
			return strings.ToLower(k) + "/" + n
		}),
		col("Message", tString, field("message")),
		col("Count", tInt, count("count")),
	},
	{Kind: "Secret"}: {},
}

func jobDuration(u *unstructured.Unstructured) string {
	start, ok := parseTime(u, "status", "startTime")
	if !ok {
		return ""
	}
	end, ok := parseTime(u, "status", "completionTime")
	if !ok {
		end = now()
	}
	return humanDuration(end.Sub(start))
}

func parseTime(u *unstructured.Unstructured, path ...string) (time.Time, bool) {
	s, _, _ := unstructured.NestedString(u.Object, path...)
	t, err := time.Parse(time.RFC3339, s)
	return t, err == nil
}

// humanDuration renders d kubectl-style: 45s, 3m12s, 2h5m, 3d4h.
func humanDuration(d time.Duration) string {
	s := int64(d.Round(time.Second) / time.Second)
	if s < 0 {
		s = 0
	}
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		if s%60 == 0 {
			return fmt.Sprintf("%dm", s/60)
		}
		return fmt.Sprintf("%dm%ds", s/60, s%60)
	case s < 86400:
		if (s/60)%60 == 0 {
			return fmt.Sprintf("%dh", s/3600)
		}
		return fmt.Sprintf("%dh%dm", s/3600, (s/60)%60)
	}
	if (s/3600)%24 == 0 {
		return fmt.Sprintf("%dd", s/86400)
	}
	return fmt.Sprintf("%dd%dh", s/86400, (s/3600)%24)
}

func servicePorts(u *unstructured.Unstructured) string {
	ports, _, _ := unstructured.NestedSlice(u.Object, "spec", "ports")
	var out []string
	for _, raw := range ports {
		p, _ := raw.(map[string]any)
		proto, _ := p["protocol"].(string)
		if proto == "" {
			proto = "TCP"
		}
		s := strconv.FormatInt(toInt(p["port"]), 10)
		if np := toInt(p["nodePort"]); np != 0 {
			s += ":" + strconv.FormatInt(np, 10)
		}
		out = append(out, s+"/"+proto)
	}
	return strings.Join(out, ",")
}

func nodeRoles(u *unstructured.Unstructured) string {
	const prefix = "node-role.kubernetes.io/"
	var roles []string
	for k := range u.GetLabels() {
		if r, ok := strings.CutPrefix(k, prefix); ok && r != "" {
			roles = append(roles, r)
		}
	}
	if len(roles) == 0 {
		return "<none>"
	}
	sort.Strings(roles)
	return strings.Join(roles, ",")
}
