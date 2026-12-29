package core

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

// logSources are the resources whose pods OpenMultiLogs can follow, with
// their API group.
var logSources = map[string]string{
	"deployments": "apps", "statefulsets": "apps", "daemonsets": "apps", "replicasets": "apps",
	"jobs": "batch", "services": "",
}

// OpenMultiLogs streams the logs of every pod of a workload, or of a label
// selector, as one session; each session-data event names its "pod/container"
// source. Reads are allowed on read-only clusters. Every call is audited.
func (c *Core) OpenMultiLogs(ctx context.Context, req ops.MultiLogsRequest) (id string, err error) {
	page := c.pageGen()
	selector := req.Selector
	defer func() {
		ref := stream.ObjectRef{Cluster: req.Cluster, GVR: podsGVR, Namespace: req.Namespace, Name: req.Name}
		if req.Resource != "" {
			ref.GVR = resources.GVR{Group: logSources[req.Resource], Version: "v1", Resource: req.Resource}
		}
		e := auditEntry("open-logs", ref)
		e.Container = req.Container
		e.Detail = "all pods selector=" + clip(selector, maxDialogValue)
		c.recordEntry(e, err)
	}()
	conn, err := c.conn(ctx, req.Cluster)
	if err != nil {
		return "", err
	}
	if req.Namespace == "" {
		return "", apierr.New(apierr.Invalid, "namespace is required")
	}
	selector, err = c.logSelector(ctx, conn, req)
	if err != nil {
		return "", err
	}
	id, err = c.startSession(page, req.Cluster, "logs", func(sctx context.Context, s *ops.Session) error {
		err := c.multiLogsFn(sctx, conn.Kube, req, selector, func(m ops.MultiLog) {
			if m.Err != nil && authFailure(m.Err, conn.ExecAuth) {
				// Ends this session with the others of the cluster.
				_ = c.apiError(req.Cluster, conn, m.Err)
			}
			c.emit(event.Event{Type: "session-data", SessionID: s.ID, Source: m.Source, Lines: m.Lines, SourceState: m.State, Error: m.Err})
		}, ops.MultiOptions{AuthFailure: func(err error) bool { return authFailure(err, conn.ExecAuth) }})
		return c.sessionError(sctx, req.Cluster, conn, err)
	})
	if err != nil {
		return "", wrap(err)
	}
	return c.keepSession(id, req.Cluster, conn)
}

// logSelector is the pod label selector of req: the workload's, or the given
// one. A selector that matches every pod is refused.
func (c *Core) logSelector(ctx context.Context, conn *cluster.Conn, req ops.MultiLogsRequest) (string, error) {
	var sel labels.Selector
	var err error
	if req.Resource == "" {
		if sel, err = labels.Parse(req.Selector); err != nil {
			return "", apierr.New(apierr.Invalid, "malformed label selector")
		}
	} else {
		if _, ok := logSources[req.Resource]; !ok || req.Name == "" {
			return "", apierr.New(apierr.Invalid, "logs of all pods are not supported for %s", req.Resource)
		}
		var ls *metav1.LabelSelector
		get := metav1.GetOptions{}
		switch req.Resource {
		case "deployments":
			o, e := conn.Kube.AppsV1().Deployments(req.Namespace).Get(ctx, req.Name, get)
			if err = e; err == nil {
				ls = o.Spec.Selector
			}
		case "statefulsets":
			o, e := conn.Kube.AppsV1().StatefulSets(req.Namespace).Get(ctx, req.Name, get)
			if err = e; err == nil {
				ls = o.Spec.Selector
			}
		case "daemonsets":
			o, e := conn.Kube.AppsV1().DaemonSets(req.Namespace).Get(ctx, req.Name, get)
			if err = e; err == nil {
				ls = o.Spec.Selector
			}
		case "replicasets":
			o, e := conn.Kube.AppsV1().ReplicaSets(req.Namespace).Get(ctx, req.Name, get)
			if err = e; err == nil {
				ls = o.Spec.Selector
			}
		case "jobs":
			o, e := conn.Kube.BatchV1().Jobs(req.Namespace).Get(ctx, req.Name, get)
			if err = e; err == nil {
				ls = o.Spec.Selector
			}
		case "services":
			o, e := conn.Kube.CoreV1().Services(req.Namespace).Get(ctx, req.Name, get)
			if err = e; err == nil {
				ls = &metav1.LabelSelector{MatchLabels: o.Spec.Selector}
			}
		}
		if err != nil {
			return "", c.apiError(req.Cluster, conn, err)
		}
		// A nil selector selects nothing.
		if sel, err = metav1.LabelSelectorAsSelector(ls); err != nil {
			return "", apierr.New(apierr.Invalid, "malformed selector on %s", req.Name)
		}
	}
	if sel.String() == "" {
		return "", apierr.New(apierr.Invalid, "a label selector is required")
	}
	return sel.String(), nil
}
