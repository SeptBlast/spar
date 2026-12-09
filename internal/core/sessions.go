package core

import (
	"context"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

var podsGVR = resources.GVR{Version: "v1", Resource: "pods"}

// OpenLogs starts a log stream session; lines arrive as session-data events.
// Log reads are not audited.
func (c *Core) OpenLogs(ctx context.Context, req ops.LogsRequest) (string, error) {
	conn, err := c.conn(ctx, req.Cluster)
	if err != nil {
		return "", err
	}
	id := c.sessions.Start(c.ctx, "logs", func(sctx context.Context, s *ops.Session) error {
		return c.logsFn(sctx, conn.Kube, req, func(lines []string) {
			c.emit(event.Event{Type: "session-data", SessionID: s.ID, Lines: lines})
		}, ops.LogOptions{})
	})
	return id, nil
}

// OpenExec starts an interactive shell session; output arrives as
// session-data events. Every call is audited.
func (c *Core) OpenExec(ctx context.Context, req ops.ExecRequest) (id string, err error) {
	ref := stream.ObjectRef{Cluster: req.Cluster, GVR: podsGVR, Namespace: req.Namespace, Name: req.Pod}
	defer func() { c.record("exec", ref, err) }()
	if c.tags(req.Cluster).ReadOnly {
		return "", apierr.New(apierr.Forbidden, "cluster is read-only")
	}
	if req.Namespace == "" || req.Pod == "" {
		return "", apierr.New(apierr.Invalid, "namespace and pod are required")
	}
	conn, err := c.conn(ctx, req.Cluster)
	if err != nil {
		return "", err
	}
	if conn.REST == nil {
		return "", apierr.New(apierr.Internal, "cluster %q has no REST config", req.Cluster)
	}
	id = c.sessions.Start(c.ctx, "exec", func(sctx context.Context, s *ops.Session) error {
		return c.execFn(sctx, conn.REST, conn.Kube, req, s, func(chunk []byte) {
			c.emit(event.Event{Type: "session-data", SessionID: s.ID, Data: string(chunk)})
		})
	})
	return id, nil
}

// SessionInput sends UTF-8 text to a session's stdin.
func (c *Core) SessionInput(_ context.Context, id string, data string) error {
	return wrap(c.sessions.Input(id, []byte(data)))
}

// SessionResize resizes a session's terminal.
func (c *Core) SessionResize(_ context.Context, id string, cols, rows uint16) error {
	return wrap(c.sessions.Resize(id, cols, rows))
}

// CloseSession ends a session; session-closed follows asynchronously.
func (c *Core) CloseSession(_ context.Context, id string) error {
	return wrap(c.sessions.Close(id))
}

// StartPortForward forwards a local port (127.0.0.1) to a pod or Service
// port of a connected cluster (spec §5.3). Audited as port-forward.
func (c *Core) StartPortForward(ctx context.Context, req ops.PortForwardRequest) (f ops.PortForward, err error) {
	gvr := podsGVR
	if req.Kind == "service" {
		gvr = resources.GVR{Version: "v1", Resource: "services"}
	}
	ref := stream.ObjectRef{Cluster: req.Cluster, GVR: gvr, Namespace: req.Namespace, Name: req.Name}
	defer func() { c.record("port-forward", ref, err) }()
	conn, err := c.conn(ctx, req.Cluster)
	if err != nil {
		return ops.PortForward{}, err
	}
	if conn.REST == nil {
		return ops.PortForward{}, apierr.New(apierr.Internal, "cluster %q has no REST config", req.Cluster)
	}
	// The forward outlives this call: scoped to the Core, not the request.
	return c.forwards.Start(c.ctx, conn.REST, conn.Kube, req)
}

// StopPortForward ends a port forward.
func (c *Core) StopPortForward(_ context.Context, id string) error {
	return wrap(c.forwards.Stop(id))
}

// ListPortForwards returns the running port forwards.
func (c *Core) ListPortForwards(_ context.Context) ([]ops.PortForward, error) {
	return c.forwards.List(), nil
}
