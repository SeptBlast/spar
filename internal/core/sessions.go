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
	page := c.pageGen()
	defer func() {
		e := auditEntry("open-logs", stream.ObjectRef{Cluster: req.Cluster, GVR: podsGVR, Namespace: req.Namespace, Name: req.Pod})
		e.Container = req.Container
		c.recordEntry(e, err)
	}()
	conn, err := c.conn(ctx, req.Cluster)
	if err != nil {
		return "", err
	}
	id, err = c.startSession(page, req.Cluster, "logs", func(sctx context.Context, s *ops.Session) error {
		err := c.logsFn(sctx, conn.Kube, req, func(lines []string) {
			c.emit(event.Event{Type: "session-data", SessionID: s.ID, Lines: lines})
		}, ops.LogOptions{})
		return c.sessionError(sctx, req.Cluster, conn, err)
	})
	if err != nil {
		return "", wrap(err)
	}
	return c.keepSession(id, req.Cluster, conn)
}

// sessionError is apiError for the end of a log or shell session. A session
// that was cancelled reports err as it is. The broad "exec: " rule for exec
// plugin users is not applied: a container runtime uses it for a command
// that does not start.
func (c *Core) sessionError(ctx context.Context, id string, conn *cluster.Conn, err error) error {
	if err == nil || ctx.Err() != nil || !authFailure(err, false) {
		return err
	}
	return c.apiError(id, conn, err)
}

// pageGen is the current page of the UI. An Open call reads it when it
// begins and hands it to startSession.
func (c *Core) pageGen() uint64 {
	c.pageMu.RLock()
	defer c.pageMu.RUnlock()
	return c.page
}

// startSession registers a session opened by page. A page that has reloaded
// since has no tab for it, and FrontendReady may already have run: the
// session is refused and run is never called.
func (c *Core) startSession(page uint64, clusterID, kind string, run func(context.Context, *ops.Session) error) (string, error) {
	c.pageMu.RLock()
	defer c.pageMu.RUnlock()
	if page != c.page {
		return "", apierr.New(apierr.Invalid, "the page was reloaded")
	}
	return c.sessions.Start(c.ctx, clusterID, kind, run)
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
	page := c.pageGen()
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
	id, err = c.startSession(page, req.Cluster, "exec", func(sctx context.Context, s *ops.Session) error {
		err := c.execFn(sctx, conn.REST, conn.Kube, req, s, func(chunk []byte) {
			c.emit(event.Event{Type: "session-data", SessionID: s.ID, Data: string(chunk)})
		})
		return c.sessionError(sctx, req.Cluster, conn, err)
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
	c.stopRecovery(id, "")
	return wrap(c.sessions.Close(id))
}
