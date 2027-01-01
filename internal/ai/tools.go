package ai

import (
	"context"
	"encoding/json"
	"errors"

	k8sschema "k8s.io/apimachinery/pkg/runtime/schema"

	sparstream "github.com/SeptBlast/spar/internal/stream"
)

// The names of the tools of Ask.
const (
	toolList    = "list_resources"
	toolGet     = "get_resource"
	toolEvents  = "get_events"
	toolLogs    = "get_logs"
	toolMetrics = "query_metrics"
)

const (
	// maxResultBytes caps what one tool call gives the model.
	maxResultBytes = 32 << 10
	maxToolTail    = 500
	defaultTail    = 100
)

// Tool is a read the model may ask for. Run returns what the model is told.
type Tool struct {
	Def ToolDef
	Run func(ctx context.Context, args json.RawMessage) (string, error)
}

// Reader reads clusters for the tools. It is implemented by core: every method
// enforces the AI policy of the cluster it names and reads only a connected
// one, and what it returns is sanitised and redacted.
type Reader interface {
	List(ctx context.Context, cluster string, gvr k8sschema.GroupVersionResource, ns, labelSel, fieldSel string) ([]byte, error)
	Get(ctx context.Context, ref sparstream.ObjectRef) ([]byte, error)
	// Events are those of ref, or, with a ref that names only a cluster,
	// those of the namespace ns ("" for all).
	Events(ctx context.Context, ref *sparstream.ObjectRef, ns string) ([]byte, error)
	Logs(ctx context.Context, ref sparstream.ObjectRef, container string, tail int64, previous bool) ([]byte, error)
	QueryMetrics(ctx context.Context, cluster, promql, rng string) ([]byte, error)
}

// toolArgs is the union of the arguments of the five tools.
type toolArgs struct {
	sparstream.ObjectRef
	LabelSelector string `json:"labelSelector"`
	FieldSelector string `json:"fieldSelector"`
	Container     string `json:"container"`
	Tail          int64  `json:"tail"`
	Previous      bool   `json:"previous"`
	PromQL        string `json:"promql"`
	Range         string `json:"range"`
}

const (
	propCluster = `"cluster":{"type":"string","description":"cluster id, from the list in scope"}`
	propGVR     = `"gvr":{"type":"object","description":"resource type, e.g. {\"group\":\"apps\",\"version\":\"v1\",\"resource\":\"deployments\"}; group is empty for core types","properties":{"group":{"type":"string"},"version":{"type":"string"},"resource":{"type":"string"}},"required":["version","resource"]}`
	propNS      = `"namespace":{"type":"string"}`
	propName    = `"name":{"type":"string"}`
)

func toolDef(name, description, properties, required string) ToolDef {
	return ToolDef{Name: name, Description: description,
		Schema: json.RawMessage(`{"type":"object","properties":{` + properties + `},"required":[` + required + `]}`)}
}

// ReadOnlyTools are the tools of Ask, all reads (ADR 0004). The list is fixed.
func ReadOnlyTools(r Reader) []Tool {
	tool := func(def ToolDef, keepTail bool, read func(ctx context.Context, a toolArgs) ([]byte, error)) Tool {
		return Tool{Def: def, Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var a toolArgs
			if err := json.Unmarshal(raw, &a); err != nil {
				return "", errors.New("the arguments are not a JSON object of the tool's schema")
			}
			if a.Cluster == "" {
				return "", errors.New("cluster is required")
			}
			out, err := read(ctx, a)
			if err != nil {
				return "", err
			}
			return capText(string(out), maxResultBytes, keepTail), nil
		}}
	}
	return []Tool{
		tool(toolDef(toolList, "List objects of one resource type. Specs and annotations are left out; use get_resource for them.",
			propCluster+","+propGVR+","+propNS+`,"labelSelector":{"type":"string"},"fieldSelector":{"type":"string"}`,
			`"cluster","gvr"`), false, func(ctx context.Context, a toolArgs) ([]byte, error) {
			if a.GVR.Resource == "" {
				return nil, errors.New("gvr is required")
			}
			return r.List(ctx, a.Cluster, a.GVR.ToSchema(), a.Namespace, a.LabelSelector, a.FieldSelector)
		}),
		tool(toolDef(toolGet, "Get one object. A Secret shows only its key names.",
			propCluster+","+propGVR+","+propNS+","+propName, `"cluster","gvr","name"`),
			false, func(ctx context.Context, a toolArgs) ([]byte, error) {
				if a.Name == "" || a.GVR.Resource == "" {
					return nil, errors.New("gvr and name are required")
				}
				return r.Get(ctx, a.ObjectRef)
			}),
		tool(toolDef(toolEvents, "Events of one object (give gvr and name), or of a namespace (all namespaces when it is empty).",
			propCluster+","+propGVR+","+propNS+","+propName, `"cluster"`),
			false, func(ctx context.Context, a toolArgs) ([]byte, error) {
				if a.Name != "" && a.GVR.Resource == "" {
					return nil, errors.New("gvr is required with a name")
				}
				ns := a.Namespace
				if a.Name == "" {
					a.ObjectRef = sparstream.ObjectRef{Cluster: a.Cluster}
				}
				return r.Events(ctx, &a.ObjectRef, ns)
			}),
		tool(toolDef(toolLogs, "The last lines of a pod's container log, at most 500.",
			propCluster+","+propNS+`,"name":{"type":"string","description":"pod name"},"container":{"type":"string"},"tail":{"type":"integer","maximum":500},"previous":{"type":"boolean"}`,
			`"cluster","namespace","name"`), true, func(ctx context.Context, a toolArgs) ([]byte, error) {
			if a.Name == "" || a.Namespace == "" {
				return nil, errors.New("namespace and name are required")
			}
			if a.Tail <= 0 {
				a.Tail = defaultTail
			}
			a.GVR.Group, a.GVR.Version, a.GVR.Resource = "", "v1", "pods"
			return r.Logs(ctx, a.ObjectRef, a.Container, min(a.Tail, maxToolTail), a.Previous)
		}),
		tool(toolDef(toolMetrics, "Run PromQL on the cluster's metrics source: instant without range, else over the range.",
			propCluster+`,"promql":{"type":"string"},"range":{"type":"string","enum":["1h","6h","24h","7d"]}`, `"cluster","promql"`),
			false, func(ctx context.Context, a toolArgs) ([]byte, error) {
				if a.PromQL == "" {
					return nil, errors.New("promql is required")
				}
				return r.QueryMetrics(ctx, a.Cluster, a.PromQL, a.Range)
			}),
	}
}

// capText cuts s to n bytes at a line boundary and says so.
func capText(s string, n int, keepTail bool) string {
	if len(s) <= n {
		return s
	}
	cut := cutLines(s, n-len(truncatedMark)-1, keepTail)
	if keepTail {
		return truncatedMark + "\n" + cut
	}
	return cut + "\n" + truncatedMark
}
