package core

import (
	"context"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

var podsGVR = resources.GVR{Version: "v1", Resource: "pods"}

// OpenLogs starts a log stream session; lines arrive as session-data events.
// Every call is audited.
func (c *Core) OpenLogs(ctx context.Context, req ops.LogsRequest) (id string, err error) {
	defer func() {
		e := auditEntry("open-logs", stream.ObjectRef{Cluster: req.Cluster, GVR: podsGVR, Namespace: req.Namespace, Name: req.Pod})
		e.Container = req.Container
		c.recordEntry(e, err)
	}()
	conn, err := c.conn(ctx, req.Cluster)
	if err != nil {
		return "", err
	}
	id, err = c.sessions.Start(c.ctx, req.Cluster, "logs", func(sctx context.Context, s *ops.Session) error {
		return c.logsFn(sctx, conn.Kube, req, func(lines []string) {
			c.emit(event.Event{Type: "session-data", SessionID: s.ID, Lines: lines})
		}, ops.LogOptions{})
	})
	if err != nil {
		return "", wrap(err)
	}
	return c.keepSession(id, req.Cluster, conn)
}

// keepSession closes a just-started session whose cluster was disconnected
// or replaced before the session was registered, when CloseCluster could not
// see it.
func (c *Core) keepSession(id, clusterID string, conn *cluster.Conn) (string, error) {
	if cur, ok := c.clusters.Get(clusterID); ok && cur == conn {
		return id, nil
	}
	_ = c.sessions.Close(id) // already gone is fine
	return "", apierr.New(apierr.Unreachable, "cluster %q was disconnected", clusterID)
}

// OpenExec starts an interactive shell session; output arrives as
// session-data events. Every call is audited.
func (c *Core) OpenExec(ctx context.Context, req ops.ExecRequest) (id string, err error) {
	defer func() {
		e := auditEntry("exec", stream.ObjectRef{Cluster: req.Cluster, GVR: podsGVR, Namespace: req.Namespace, Name: req.Pod})
		e.Container, e.Command = req.Container, req.Command
		c.recordEntry(e, err)
	}()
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
	id, err = c.sessions.Start(c.ctx, req.Cluster, "exec", func(sctx context.Context, s *ops.Session) error {
		return c.execFn(sctx, conn.REST, conn.Kube, req, s, func(chunk []byte) {
			c.emit(event.Event{Type: "session-data", SessionID: s.ID, Data: string(chunk)})
		})
	})
	if err != nil {
		return "", wrap(err)
	}
	// Re-read after registering: a concurrent read-only tag either is seen
	// here or finds the session to close.
	if c.tags(req.Cluster).ReadOnly {
		_ = c.sessions.Close(id)
		return "", apierr.New(apierr.Forbidden, "cluster is read-only")
	}
	return c.keepSession(id, req.Cluster, conn)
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
