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
	// attempted: the pod may exist. It is written before openGated releases
	// the session, which reads it.
	attempted := false
	prepare := func() error {
		if _, err := conn.Kube.CoreV1().Nodes().Get(ctx, ref.Name, metav1.GetOptions{}); err != nil {
			return c.apiError(ref.Cluster, conn, err)
		}
		c.setLiveShell(name, true)
		_, err := conn.Kube.CoreV1().Pods(nodeShellNamespace).Create(ctx, nodeShellPod(name, ref.Name, image, owner, instance), metav1.CreateOptions{})
		// An error that is not the API server's answer may follow a create.
		var status apierrors.APIStatus
		attempted = err == nil || !errors.As(err, &status)
		if err != nil {
			if !attempted {
				c.setLiveShell(name, false)
			}
			return c.apiError(ref.Cluster, conn, err)
		}
		return nil
	}
	return c.openGated(ref.Cluster, ops.KindNodeShell, conn, guard, prepare,
		func(sctx context.Context, s *ops.Session, prepared bool) error {
			if attempted {
				defer c.deleteNodeShell(ref.Cluster, conn, name)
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

func (c *Core) isLiveShell(name string) bool {
	c.shellMu.Lock()
	defer c.shellMu.Unlock()
	return c.liveShells[name]
}

// pendingShell is a node shell pod whose delete failed; it is tried again
// when its cluster connects.
type pendingShell struct{ cluster, name string }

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
func (c *Core) deleteNodeShell(clusterID string, conn *cluster.Conn, name string) {
	p := pendingShell{clusterID, name}
	if !c.mayDelete(clusterID, conn) {
		c.leaveShell(p, apierr.New(apierr.Unreachable, "the cluster is not reachable"))
		return
	}
	err := c.deleteShellPod(c.ctx, conn, name)
	if err == nil {
		c.shellDeleted("node-shell-delete", p)
		return
	}
	go c.retryShellDelete(p, conn, err)
}

// retryShellDelete tries again with backoff while conn is current.
func (c *Core) retryShellDelete(p pendingShell, conn *cluster.Conn, err error) {
	for _, delay := range c.shellRetry {
		select {
		case <-c.ctx.Done():
			return // cleanupNodeShells of a later run finds it
		case <-time.After(delay):
		}
		if cur, ok := c.clusters.Get(p.cluster); !ok || cur != conn {
			break
		}
		if err = c.deleteShellPod(c.ctx, conn, p.name); err == nil {
			c.shellDeleted("node-shell-delete", p)
			return
		}
	}
	c.leaveShell(p, err)
}

// leaveShell keeps a pod that could not be deleted for the next connect, and
// tells the user.
func (c *Core) leaveShell(p pendingShell, cause error) {
	c.shellMu.Lock()
	c.pendingShells[p] = true
	delete(c.liveShells, p.name)
	c.shellMu.Unlock()
	slog.Error("core: node shell pod not deleted", "cluster", p.cluster, "pod", p.name, "err", cause)
	c.record("node-shell-delete", shellRef(p), cause)
	c.emit(event.Event{Type: leftoverEvent, Error: apierr.New(apierr.As(cause).Code,
		"The privileged node shell pod %s/%s on cluster %q could not be deleted. Spar tries again when the cluster reconnects; until then delete it yourself.",
		nodeShellNamespace, p.name, p.cluster)})
}

// flushPendingShells is the cluster manager's connect hook: a cluster is
// Ready again, by the user or by the manager's own retry.
func (c *Core) flushPendingShells(id string, conn *cluster.Conn) {
	c.shellMu.Lock()
	var due []pendingShell
	for p := range c.pendingShells {
		if p.cluster == id {
			due = append(due, p)
			delete(c.pendingShells, p)
		}
	}
	c.shellMu.Unlock()
	for _, p := range due {
		go func() {
			if err := c.deleteShellPod(c.ctx, conn, p.name); err != nil {
				c.retryShellDelete(p, conn, err)
				return
			}
			c.shellDeleted("node-shell-delete", p)
		}()
	}
}

// deleteShellPod force-deletes one node shell pod; a missing one is deleted.
func (c *Core) deleteShellPod(ctx context.Context, conn *cluster.Conn, name string) error {
	ctx, cancel := context.WithTimeout(ctx, nodeShellTimeout)
	defer cancel()
	grace := int64(0)
	err := conn.Kube.CoreV1().Pods(nodeShellNamespace).Delete(ctx, name, metav1.DeleteOptions{GracePeriodSeconds: &grace})
	if err == nil || apierrors.IsNotFound(err) {
		return nil
	}
	return apierr.FromK8s(err)
}

func shellRef(p pendingShell) stream.ObjectRef {
	return stream.ObjectRef{Cluster: p.cluster, GVR: podsGVR, Namespace: nodeShellNamespace, Name: p.name}
}

// shellDeleted audits a removed pod and forgets it.
func (c *Core) shellDeleted(verb string, p pendingShell) {
	c.shellMu.Lock()
	delete(c.pendingShells, p)
	delete(c.liveShells, p.name)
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
		if p.Labels[ownerLabel] != owner || c.isLiveShell(p.Name) {
			continue
		}
		if inst := p.Labels[instanceLabel]; inst != "" && inst != own && !c.instanceGone(inst) {
			continue
		}
		pending := pendingShell{clusterID, p.Name}
		if err := c.deleteShellPod(ctx, conn, p.Name); err != nil {
			slog.Error("core: delete orphaned node shell pod", "cluster", clusterID, "pod", p.Name, "err", err)
			c.record("node-shell-cleanup", shellRef(pending), err)
			continue
		}
		c.shellDeleted("node-shell-cleanup", pending)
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
