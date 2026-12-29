package core

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/streaming/pkg/httpstream"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cache"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/forward"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

type forwardDialFunc func(ctx context.Context, cfg *rest.Config, kube kubernetes.Interface, namespace, pod string) (httpstream.Connection, error)

var forwardGVRs = map[string]resources.GVR{
	forward.KindPod:         podsGVR,
	forward.KindService:     {Version: "v1", Resource: "services"},
	forward.KindDeployment:  {Group: "apps", Version: "v1", Resource: "deployments"},
	forward.KindStatefulSet: {Group: "apps", Version: "v1", Resource: "statefulsets"},
}

// forwardUpstream reaches one target over the connection the forward was
// started on; the forward ends with that connection. A forward calls it from
// one goroutine at a time.
type forwardUpstream struct {
	c      *Core
	conn   *cluster.Conn
	target forward.Target

	// The failure streaks of an exec-plugin cluster. ADR 0008 forbids
	// retrying one in the background while it is unreachable, where its
	// plugin could open a login; they end by the informers' outage rule.
	resolveOutage, dialOutage *cache.Outage
}

func (c *Core) forwardUpstream(conn *cluster.Conn, t forward.Target) *forwardUpstream {
	return &forwardUpstream{
		c: c, conn: conn, target: t,
		resolveOutage: cache.NewOutage(c.forwardClock), dialOutage: cache.NewOutage(c.forwardClock),
	}
}

func (u *forwardUpstream) Resolve(ctx context.Context, prefer forward.Backend) (forward.Backend, error) {
	b, err := forward.Resolve(ctx, u.conn.Kube, u.target, prefer)
	if err == nil {
		u.exhausted(u.resolveOutage, nil)
		return b, nil
	}
	ae := u.c.apiError(u.target.Cluster, u.conn, err)
	if u.exhausted(u.resolveOutage, ae) {
		// The API server cannot be asked: drop the connection, which ends
		// this cluster's forwards and everything else that would retry it.
		u.c.clusters.MarkUnreachable(u.target.Cluster, u.conn, ae.Message)
	}
	return b, ae
}

func (u *forwardUpstream) Dial(ctx context.Context, b forward.Backend) (httpstream.Connection, error) {
	s, err := u.c.forwardDialFn(ctx, u.conn.REST, u.conn.Kube, u.target.Namespace, b.Pod)
	if err == nil {
		u.exhausted(u.dialOutage, nil)
		return s, nil
	}
	ae := u.c.apiError(u.target.Cluster, u.conn, err)
	if u.exhausted(u.dialOutage, ae) {
		// The pod was just resolved, so only this forward gives up.
		return nil, fmt.Errorf("%w: %w", forward.ErrGiveUp, ae)
	}
	return nil, ae
}

// exhausted records an outcome on an exec-plugin cluster and reports whether
// it has now been unreachable for long enough to stop retrying.
func (u *forwardUpstream) exhausted(o *cache.Outage, err *apierr.Error) bool {
	if !u.conn.ExecAuth {
		return false
	}
	// Any other code is an answer and ends the streak.
	if err == nil || err.Code != apierr.Unreachable {
		return o.Observe(nil, true)
	}
	return o.Observe(err, true)
}

func forwardRef(t forward.Target) stream.ObjectRef {
	return stream.ObjectRef{Cluster: t.Cluster, GVR: forwardGVRs[t.Kind], Namespace: t.Namespace, Name: t.Name}
}

func validForward(req forward.Request) error {
	if _, ok := forwardGVRs[req.Kind]; !ok {
		return apierr.New(apierr.Invalid, "cannot forward to a %q", req.Kind)
	}
	if req.Namespace == "" || req.Name == "" || req.Port == "" {
		return apierr.New(apierr.Invalid, "namespace, name and port are required")
	}
	if req.LocalPort < 0 || req.LocalPort > 65535 {
		return apierr.New(apierr.Invalid, "local port must be between 0 and 65535")
	}
	return nil
}

// StartPortForward listens on 127.0.0.1 and forwards to a pod, or to a pod
// behind a Service, Deployment or StatefulSet, until stopped. State changes
// arrive as port-forward events. It is refused on read-only clusters and
// audited.
func (c *Core) StartPortForward(ctx context.Context, req forward.Request) (forward.Forward, error) {
	return c.startForward(ctx, req, "")
}

func (c *Core) startForward(ctx context.Context, req forward.Request, savedID string) (out forward.Forward, err error) {
	defer func() {
		detail := fmt.Sprintf("kind=%s port=%s localPort=%d", req.Kind, req.Port, req.LocalPort)
		if savedID != "" {
			detail += " saved=" + savedID
		}
		if err == nil {
			detail += fmt.Sprintf(" address=%s pod=%s:%d id=%s", out.Address, out.Pod, out.PodPort, out.ID)
		}
		c.recordAction("port-forward-start", forwardRef(req.Target()), detail, err)
	}()
	conn, err := c.writeConn(ctx, req.Cluster)
	if err != nil {
		return forward.Forward{}, err
	}
	if err := validForward(req); err != nil {
		return forward.Forward{}, err
	}
	if conn.REST == nil {
		return forward.Forward{}, apierr.New(apierr.Internal, "cluster %q has no REST config", req.Cluster)
	}
	up := c.forwardUpstream(conn, req.Target())
	backend, err := up.Resolve(ctx, forward.Backend{})
	if err != nil {
		return forward.Forward{}, err
	}
	out, err = c.forwards.Start(c.ctx, req, savedID, up, backend)
	if err != nil {
		return forward.Forward{}, wrap(err)
	}
	// Re-read after registering: a concurrent read-only tag or disconnect
	// either is seen here or finds the forward to stop.
	if c.tags(req.Cluster).ReadOnly {
		_, _ = c.forwards.Stop(out.ID, readOnlyMessage) // already gone is fine
		return forward.Forward{}, apierr.New(apierr.Forbidden, readOnlyMessage)
	}
	if cur, ok := c.clusters.Get(req.Cluster); !ok || cur != conn {
		_, _ = c.forwards.Stop(out.ID, "cluster disconnected")
		return forward.Forward{}, apierr.New(apierr.Unreachable, "cluster %q was disconnected", req.Cluster)
	}
	return out, nil
}

// StopPortForward ends a forward and frees its local port.
func (c *Core) StopPortForward(_ context.Context, id string) error {
	f, err := c.forwards.Stop(id, "stopped")
	if err != nil {
		c.recordAction("port-forward-stop", stream.ObjectRef{}, "id="+id, err)
		return wrap(err)
	}
	c.auditForwardStop(f)
	return nil
}

func (c *Core) auditForwardStop(f forward.Forward) {
	c.recordAction("port-forward-stop", forwardRef(f.Target),
		fmt.Sprintf("kind=%s port=%s address=%s id=%s reason=%q", f.Kind, f.Port, f.Address, f.ID, f.Reason), nil)
}

// stopForwards ends every forward of cluster id.
func (c *Core) stopForwards(id, reason string) {
	for _, f := range c.forwards.StopCluster(id, reason) {
		c.auditForwardStop(f)
	}
}

// stopConnForwards ends the forwards of cluster id that were started on conn.
func (c *Core) stopConnForwards(id string, conn *cluster.Conn, reason string) {
	onConn := func(u forward.Upstream) bool {
		fu, ok := u.(*forwardUpstream)
		return ok && fu.conn == conn
	}
	for _, f := range c.forwards.StopOwned(id, onConn, reason) {
		c.auditForwardStop(f)
	}
}

// ListPortForwards returns the running and failed forwards, oldest first.
func (c *Core) ListPortForwards(_ context.Context) ([]forward.Forward, error) {
	return c.forwards.List(), nil
}

// contextCluster is the current ID of the context a saved forward is bound
// to, or "" while it is not loaded.
func contextCluster(infos []cluster.Info, e forward.Entry) string {
	i := slices.IndexFunc(infos, func(i cluster.Info) bool {
		return i.Name == e.Context && absFile(i.File) == e.File
	})
	if i < 0 {
		return ""
	}
	return infos[i].ID
}

func absFile(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return filepath.Clean(p)
}

// ListSavedForwards returns the saved forwards. Listing starts nothing.
func (c *Core) ListSavedForwards(_ context.Context) ([]forward.Saved, error) {
	entries, err := c.savedForwards.List()
	if err != nil {
		return nil, wrap(err)
	}
	infos := c.clusters.List()
	out := make([]forward.Saved, 0, len(entries))
	for _, e := range entries {
		out = append(out, forward.Saved{Entry: e, Cluster: contextCluster(infos, e)})
	}
	return out, nil
}

// SaveForward keeps a forward in ~/.spar/forwards.json, bound to the
// cluster's kubeconfig file and context. It does not start it.
func (c *Core) SaveForward(_ context.Context, req forward.Request) (out forward.Saved, err error) {
	defer func() {
		c.recordAction("port-forward-save", forwardRef(req.Target()),
			fmt.Sprintf("kind=%s port=%s localPort=%d saved=%s", req.Kind, req.Port, req.LocalPort, out.ID), err)
	}()
	if c.tags(req.Cluster).ReadOnly {
		return forward.Saved{}, apierr.New(apierr.Forbidden, readOnlyMessage)
	}
	if err := validForward(req); err != nil {
		return forward.Saved{}, err
	}
	infos := c.clusters.List()
	i := slices.IndexFunc(infos, func(i cluster.Info) bool { return i.ID == req.Cluster })
	if i < 0 {
		return forward.Saved{}, apierr.New(apierr.NotFound, "cluster %q not found", req.Cluster)
	}
	e, err := c.savedForwards.Add(forward.Entry{
		File: absFile(infos[i].File), Context: infos[i].Name,
		Namespace: req.Namespace, Kind: req.Kind, Name: req.Name, Port: req.Port, LocalPort: req.LocalPort,
	})
	if err != nil {
		return forward.Saved{}, wrap(err)
	}
	return forward.Saved{Entry: e, Cluster: req.Cluster}, nil
}

// DeleteSavedForward removes a saved forward; a running one keeps running.
func (c *Core) DeleteSavedForward(_ context.Context, id string) (err error) {
	var e forward.Entry
	defer func() {
		t := forward.Target{Cluster: contextCluster(c.clusters.List(), e), Namespace: e.Namespace, Kind: e.Kind, Name: e.Name}
		c.recordAction("port-forward-delete-saved", forwardRef(t), "saved="+id, err)
	}()
	e, err = c.savedForwards.Delete(id)
	return wrap(err)
}

// StartSavedForward starts a saved forward on the context it is bound to.
// Only a user action calls it: saved forwards never start by themselves.
func (c *Core) StartSavedForward(ctx context.Context, id string) (forward.Forward, error) {
	e, err := c.savedForwards.Get(id)
	var cid string
	if err == nil {
		if cid = contextCluster(c.clusters.List(), e); cid == "" {
			err = apierr.New(apierr.NotFound, "context %q of %s is not loaded", e.Context, e.File)
		}
	}
	if err != nil {
		c.recordAction("port-forward-start", stream.ObjectRef{}, "saved="+id, err)
		return forward.Forward{}, wrap(err)
	}
	return c.startForward(ctx, forward.Request{
		Cluster: cid, Namespace: e.Namespace, Kind: e.Kind, Name: e.Name, Port: e.Port, LocalPort: e.LocalPort,
	}, e.ID)
}
