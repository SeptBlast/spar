package core

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	utilrand "k8s.io/apimachinery/pkg/util/rand"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/stream"
)

const (
	nodeShellNamespace = "kube-system"
	nodeShellPrefix    = "spar-node-shell-"
	// nodeShellLabel marks node shell pods; ownerLabel holds the id of the
	// Spar install that made one.
	nodeShellLabel = "spar.dev/node-shell"
	ownerLabel     = "spar.dev/owner"
	ownerFile      = "owner-id"
	// instanceLabel holds the id of the process that made the pod.
	instanceLabel = "spar.dev/instance"
	// attemptAnnotation is unique to one create call: after an ambiguous
	// error it tells that the pod under the name is the one that call made.
	attemptAnnotation = "spar.dev/attempt"

	nodeShellDeadline = int64(3600)
	nodeShellTimeout  = 30 * time.Second

	// leftoverEvent tells the UI a node shell pod could not be deleted.
	leftoverEvent = "node-shell-leftover"

	nodeShellWarning = "A node shell is a privileged pod that runs commands as root on the node's host."
)

// nodeShellCommand enters the host's namespaces and starts its bash, or sh.
var nodeShellCommand = []string{
	"nsenter", "-t", "1", "-m", "-u", "-i", "-n", "-p", "--",
	"sh", "-c", "command -v bash >/dev/null 2>&1 && exec bash -l; exec sh -l",
}

// shellRetryDelays are the pauses before a failed delete is tried again.
var shellRetryDelays = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}

// nodeShellGuard refuses node shells on read-only clusters and on clusters
// where they are not enabled.
func (c *Core) nodeShellGuard(id string) error {
	switch tags := c.tags(id); {
	case tags.ReadOnly:
		return apierr.New(apierr.Forbidden, readOnlyMessage)
	case !tags.NodeShell:
		return apierr.New(apierr.Forbidden, "node shell is not enabled for this cluster")
	}
	return nil
}

// OpenNodeShell starts a privileged pod on the node and opens a terminal
// attached to it. The pod is deleted when the session ends. Every call is
// audited.
func (c *Core) OpenNodeShell(ctx context.Context, ref stream.ObjectRef) (id string, err error) {
	page := c.pageGen()
	image := imageOrDefault(c.clusters.Config().NodeShellImage)
	name := nodeShellPrefix + utilrand.String(5)
	defer func() {
		c.recordAction("node-shell", ref, "image="+image+" pod="+nodeShellNamespace+"/"+name, err)
	}()
	guard := func() error { return c.nodeShellGuard(ref.Cluster) }
	if err := guard(); err != nil {
		return "", err
	}
	conn, err := c.conn(ctx, ref.Cluster)
	if err != nil {
		return "", err
	}
	if err := requireResource(ref, "", "nodes"); err != nil {
		return "", err
	}
	if conn.REST == nil {
		return "", apierr.New(apierr.Internal, "cluster %q has no REST config", ref.Cluster)
	}
	owner, err := c.ownerID(true)
	if err != nil {
		return "", err
	}
	instance, err := c.instanceID()
	if err != nil {
		return "", err
	}
	exec := ops.ExecRequest{Cluster: ref.Cluster, Namespace: nodeShellNamespace, Pod: name, Container: "shell"}
	// attempted: the pod may exist, with uid when the create answered. Both
	// are written before openGated releases the session, which reads them.
	attempted := false
	var uid types.UID
	attempt := utilrand.String(16)
	prepare := func(ctx context.Context, recheck func() error) error {
		if _, err := conn.Kube.CoreV1().Nodes().Get(ctx, ref.Name, metav1.GetOptions{}); err != nil {
			return c.apiError(ref.Cluster, conn, err)
		}
		if err := recheck(); err != nil {
			return err
		}
		c.setLiveShell(name, true)
		pod := nodeShellPod(name, ref.Name, image, owner, instance)
		pod.Annotations[attemptAnnotation] = attempt
		created, err := conn.Kube.CoreV1().Pods(nodeShellNamespace).Create(ctx, pod, metav1.CreateOptions{})
		// An error that is not the API server's answer may follow a create.
		var status apierrors.APIStatus
		attempted = err == nil || !errors.As(err, &status)
		if err != nil {
			if !attempted {
				c.setLiveShell(name, false)
			}
			return c.apiError(ref.Cluster, conn, err)
		}
		uid = created.UID
		return nil
	}
	return c.openGated(ctx, page, ref.Cluster, ops.KindNodeShell, conn, guard, prepare,
		func(sctx context.Context, s *ops.Session, prepared bool) error {
			if attempted {
				defer c.deleteNodeShell(pendingShell{ref.Cluster, name}, conn, shellRemoval{uid: uid, attempt: attempt, verb: "node-shell-delete"})
			}
			if !prepared {
				return nil
			}
			return c.attachSession(sctx, conn, exec, image, s)
		})
}

func nodeShellPod(name, node, image, owner, instance string) *corev1.Pod {
	yes, no := true, false
	deadline, grace := nodeShellDeadline, int64(0)
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: nodeShellNamespace,
			Labels:      map[string]string{nodeShellLabel: "true", ownerLabel: owner, instanceLabel: instance},
			Annotations: map[string]string{ownerLabel: owner},
		},
		Spec: corev1.PodSpec{
			NodeName:                      node,
			HostPID:                       true,
			HostNetwork:                   true,
			RestartPolicy:                 corev1.RestartPolicyNever,
			ActiveDeadlineSeconds:         &deadline,
			TerminationGracePeriodSeconds: &grace,
			AutomountServiceAccountToken:  &no,
			Tolerations:                   []corev1.Toleration{{Operator: corev1.TolerationOpExists}},
			Containers: []corev1.Container{{
				Name: "shell", Image: image, Command: nodeShellCommand,
				Stdin: true, StdinOnce: true, TTY: true,
				SecurityContext: &corev1.SecurityContext{Privileged: &yes},
			}},
		},
	}
}

func (c *Core) setLiveShell(name string, live bool) {
	c.shellMu.Lock()
	defer c.shellMu.Unlock()
	if live {
		c.liveShells[name] = true
	} else {
		delete(c.liveShells, name)
	}
}

// pendingShell names a node shell pod that is still to delete.
type pendingShell struct{ cluster, name string }

// shellRemoval is the deletion of one node shell pod. It stays in
// pendingShells until the pod is gone. At most one goroutine owns it at a
// time; the others hand it a newer connection through conn, gen and wake.
type shellRemoval struct {
	// uid is the pod to delete, never another one under the same name.
	// Empty after an ambiguous create: attempt then identifies the pod.
	// Only the owner changes it.
	uid     types.UID
	attempt string
	verb    string // for the audit log
	conn    *cluster.Conn
	gen     uint64 // counts the connections handed over
	owned   bool
	wake    chan struct{}
}

// claimShell hands the removal of p, to be tried on conn, to the caller. If
// another goroutine owns it, that one is told to try on conn now instead.
// The caller holds shellMu.
func (c *Core) claimShell(p pendingShell, conn *cluster.Conn, fresh shellRemoval) (*shellRemoval, bool) {
	r := c.pendingShells[p]
	if r == nil {
		r = &fresh
		r.wake = make(chan struct{}, 1)
		c.pendingShells[p] = r
	}
	r.conn = conn
	r.gen++
	if r.owned {
		select {
		case r.wake <- struct{}{}:
		default:
		}
		return r, false
	}
	r.owned = true
	return r, true
}

// mayDelete reports whether a delete on conn may be sent without running a
// credential plugin unasked: with expired credentials, or an exec plugin's
// cluster gone unreachable, nothing contacts it until the user reconnects.
func (c *Core) mayDelete(clusterID string, conn *cluster.Conn) bool {
	for _, info := range c.clusters.List() {
		if info.ID == clusterID {
			return info.State != cluster.AuthExpired && (info.State != cluster.Unreachable || !conn.ExecAuth)
		}
	}
	return true
}

// deleteNodeShell removes the pod of an ended session. A failed delete is
// retried, without holding the session open, then left pending.
func (c *Core) deleteNodeShell(p pendingShell, conn *cluster.Conn, fresh shellRemoval) {
	c.shellMu.Lock()
	delete(c.liveShells, p.name)
	r, mine := c.claimShell(p, conn, fresh)
	c.shellMu.Unlock()
	if mine {
		c.removeShell(c.ctx, p, r)
	}
}

// shellTry is the outcome of one delete.
type shellTry struct {
	gen   uint64 // the connection it used
	final bool   // trying that connection again is no use
	err   error
}

// tryShellDelete deletes the pod of a removal the caller owns, on the latest
// connection handed to it. A retry is only sent while that connection is the
// cluster's; a first try also on one just disconnected.
func (c *Core) tryShellDelete(ctx context.Context, p pendingShell, r *shellRemoval, retry bool) shellTry {
	c.shellMu.Lock()
	conn, out, uid := r.conn, shellTry{gen: r.gen}, r.uid
	select {
	case <-r.wake: // this try serves it
	default:
	}
	c.shellMu.Unlock()
	if cur, ok := c.clusters.Get(p.cluster); (retry && (!ok || cur != conn)) || !c.mayDelete(p.cluster, conn) {
		out.final, out.err = true, apierr.New(apierr.Unreachable, "the cluster is not reachable")
		return out
	}
	uid, err := c.deleteShellPod(ctx, conn, p.name, uid, r.attempt)
	c.shellMu.Lock()
	r.uid = uid
	c.shellMu.Unlock()
	if err != nil {
		if authFailure(err, conn.ExecAuth) {
			out.final = true
		}
		out.err = c.apiError(p.cluster, conn, err)
	}
	return out
}

// removeShell tries once for the caller and leaves what is left to retries.
func (c *Core) removeShell(ctx context.Context, p pendingShell, r *shellRemoval) {
	try := c.tryShellDelete(ctx, p, r, false)
	switch {
	case try.err == nil:
		c.shellDeleted(r.verb, p)
	case try.final && c.leaveShell(p, r, try):
	default:
		go c.retryShellDelete(p, r, try)
	}
}

// retryShellDelete tries again with backoff, and at once when a connect hands
// over a connection.
func (c *Core) retryShellDelete(p pendingShell, r *shellRemoval, try shellTry) {
	for i := 0; ; {
		switch {
		case !try.final && i < len(c.shellRetry):
			select {
			case <-c.ctx.Done():
				return // cleanupNodeShells of a later run finds it
			case <-time.After(c.shellRetry[i]):
				i++
			case <-r.wake:
				i = 0
			}
		case c.leaveShell(p, r, try):
			return
		default:
			i = 0 // a connect handed over a connection meanwhile
		}
		if try = c.tryShellDelete(c.ctx, p, r, true); try.err == nil {
			c.shellDeleted(r.verb, p)
			return
		}
	}
}

// leaveShell gives up a removal until the next connect, and tells the user.
// It reports false, keeping the caller as owner, if a connect handed over a
// connection since try.
func (c *Core) leaveShell(p pendingShell, r *shellRemoval, try shellTry) bool {
	c.shellMu.Lock()
	if r.gen != try.gen {
		c.shellMu.Unlock()
		return false
	}
	r.owned = false
	c.shellMu.Unlock()
	slog.Error("core: node shell pod not deleted", "cluster", p.cluster, "pod", p.name, "err", try.err)
	c.record(r.verb, shellRef(p), try.err)
	c.emit(event.Event{Type: leftoverEvent, Error: apierr.New(apierr.As(try.err).Code,
		"The privileged node shell pod %s/%s on cluster %q could not be deleted. Spar tries again when the cluster reconnects; until then delete it yourself.",
		nodeShellNamespace, p.name, p.cluster)})
	return true
}

// flushPendingShells is the cluster manager's connect hook: a cluster is
// Ready again, by the user or by the manager's own retry.
func (c *Core) flushPendingShells(id string, conn *cluster.Conn) {
	c.shellMu.Lock()
	defer c.shellMu.Unlock()
	for p := range c.pendingShells {
		if p.cluster != id {
			continue
		}
		if r, mine := c.claimShell(p, conn, shellRemoval{}); mine {
			go c.removeShell(c.ctx, p, r)
		}
	}
}

// deleteShellPod force-deletes the node shell pod uid; a missing or replaced
// one is deleted. Without a uid, the pod under name is adopted only if it
// carries attempt. It returns the uid and the API's error as it is.
func (c *Core) deleteShellPod(ctx context.Context, conn *cluster.Conn, name string, uid types.UID, attempt string) (types.UID, error) {
	ctx, cancel := context.WithTimeout(ctx, nodeShellTimeout)
	defer cancel()
	pods := conn.Kube.CoreV1().Pods(nodeShellNamespace)
	if uid == "" {
		pod, err := pods.Get(ctx, name, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			return "", nil
		case err != nil:
			return "", err
		case pod.Annotations[attemptAnnotation] != attempt:
			return "", nil
		}
		uid = pod.UID
	}
	grace := int64(0)
	err := pods.Delete(ctx, name, metav1.DeleteOptions{GracePeriodSeconds: &grace, Preconditions: &metav1.Preconditions{UID: &uid}})
	switch {
	case apierrors.IsNotFound(err):
		return uid, nil
	case apierrors.IsConflict(err):
		// The precondition: another pod has the name now.
		if pod, getErr := pods.Get(ctx, name, metav1.GetOptions{}); apierrors.IsNotFound(getErr) || (getErr == nil && pod.UID != uid) {
			return uid, nil
		}
	}
	return uid, err
}

func shellRef(p pendingShell) stream.ObjectRef {
	return stream.ObjectRef{Cluster: p.cluster, GVR: podsGVR, Namespace: nodeShellNamespace, Name: p.name}
}

// shellDeleted audits a removed pod and forgets it.
func (c *Core) shellDeleted(verb string, p pendingShell) {
	c.shellMu.Lock()
	delete(c.pendingShells, p)
	c.shellMu.Unlock()
	c.record(verb, shellRef(p), nil)
}

// startCleanup runs cleanupNodeShells until the connection is dropped.
func (c *Core) startCleanup(clusterID string, conn *cluster.Conn) {
	ctx, cancel := context.WithTimeout(c.ctx, nodeShellTimeout)
	c.shellMu.Lock()
	if stop := c.cleanups[clusterID]; stop != nil {
		stop()
	}
	c.cleanups[clusterID] = cancel
	c.shellMu.Unlock()
	go func() {
		defer cancel()
		c.cleanupNodeShells(ctx, clusterID, conn)
	}()
}

func (c *Core) stopCleanup(clusterID string) {
	c.shellMu.Lock()
	defer c.shellMu.Unlock()
	if stop := c.cleanups[clusterID]; stop != nil {
		stop()
		delete(c.cleanups, clusterID)
	}
}

// cleanupNodeShells deletes the node shell pods this install left on a
// cluster the user just connected. Pods of other installs, of other running
// Spar processes, and shells open in this one are never touched. It does
// nothing, and makes no call, if this install never opened a node shell.
func (c *Core) cleanupNodeShells(ctx context.Context, clusterID string, conn *cluster.Conn) {
	owner, err := c.ownerID(false)
	if err != nil || owner == "" {
		return
	}
	list, err := conn.Kube.CoreV1().Pods(nodeShellNamespace).List(ctx, metav1.ListOptions{
		LabelSelector: nodeShellLabel + "=true," + ownerLabel + "=" + owner,
	})
	if err != nil {
		if ctx.Err() == nil {
			err = c.apiError(clusterID, conn, err) // expired credentials end here
		}
		slog.Warn("core: look for orphaned node shells", "cluster", clusterID, "err", err)
		return
	}
	c.instanceMu.Lock()
	own := c.instance
	c.instanceMu.Unlock()
	for i := range list.Items {
		p := &list.Items[i]
		if ctx.Err() != nil {
			return
		}
		// The labels again: never delete what another install owns.
		if p.Labels[ownerLabel] != owner {
			continue
		}
		if inst := p.Labels[instanceLabel]; inst != "" && inst != own && !c.instanceGone(inst) {
			continue
		}
		pending := pendingShell{clusterID, p.Name}
		c.shellMu.Lock()
		if c.liveShells[p.Name] {
			c.shellMu.Unlock()
			continue
		}
		r, mine := c.claimShell(pending, conn, shellRemoval{uid: p.UID, attempt: p.Annotations[attemptAnnotation], verb: "node-shell-cleanup"})
		c.shellMu.Unlock()
		if mine {
			c.removeShell(ctx, pending, r)
		}
	}
	c.sweepInstances()
}

// ownerID is this install's random id, kept in the config dir with mode
// 0600. Without create, a missing one is "".
func (c *Core) ownerID(create bool) (string, error) {
	path := filepath.Join(c.dir, ownerFile)
	read := func() (string, error) {
		b, err := os.ReadFile(path) //nolint:gosec // under SPAR_HOME
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", apierr.New(apierr.Internal, "read owner id: %v", err)
		}
		id := strings.TrimSpace(string(b))
		if !validID(id) {
			return "", nil
		}
		return id, nil
	}
	id, err := read()
	if id != "" || err != nil || !create {
		return id, err
	}
	fresh, err := randomID()
	if err != nil {
		return "", err
	}
	// Written aside and linked: a concurrent first use keeps one id.
	tmp, err := os.CreateTemp(c.dir, ownerFile+".tmp-*") // mode 0600
	if err != nil {
		return "", apierr.New(apierr.Internal, "write owner id: %v", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.WriteString(fresh + "\n")
	if err := errors.Join(err, tmp.Close()); err != nil {
		return "", apierr.New(apierr.Internal, "write owner id: %v", err)
	}
	if err := os.Link(tmp.Name(), path); errors.Is(err, fs.ErrExist) {
		if id, err := read(); id != "" || err != nil {
			return id, err
		}
		if err := os.Rename(tmp.Name(), path); err != nil { // the file was unreadable as an id
			return "", apierr.New(apierr.Internal, "write owner id: %v", err)
		}
	} else if err != nil {
		return "", apierr.New(apierr.Internal, "write owner id: %v", err)
	}
	return read()
}
