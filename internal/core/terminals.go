package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/ops"
)

const (
	shellPoll         = 500 * time.Millisecond
	shellStartTimeout = 2 * time.Minute
	// exitedTailLines bounds the log shown for an exited container.
	exitedTailLines = 5000
)

// openGated registers a terminal session of kind, opened by page, before
// prepare changes the cluster, so the session cap and a concurrent guard
// change apply to it. run is the session; prepared reports that prepare
// succeeded. prepare's context ends with the request or the session, and it
// calls recheck right before its write. guard is checked again after
// registration: a concurrent tag change either is seen there or finds the
// session to close.
func (c *Core) openGated(ctx context.Context, page uint64, clusterID, kind string, conn *cluster.Conn, guard func() error,
	prepare func(ctx context.Context, recheck func() error) error,
	run func(ctx context.Context, s *ops.Session, prepared bool) error,
) (string, error) {
	ready := make(chan bool, 1)
	sessionCtx := make(chan context.Context, 1)
	prepared := false
	defer func() { ready <- prepared }()
	id, err := c.startSession(page, clusterID, kind, func(sctx context.Context, s *ops.Session) error {
		sessionCtx <- sctx
		return run(sctx, s, <-ready)
	})
	if err != nil {
		return "", wrap(err)
	}
	sctx := <-sessionCtx
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(sctx, cancel)()
	recheck := func() error {
		if err := guard(); err != nil {
			return err
		}
		if cur, ok := c.clusters.Get(clusterID); !ok || cur != conn {
			return apierr.New(apierr.Unreachable, "cluster %q was disconnected", clusterID)
		}
		if sctx.Err() != nil {
			return apierr.New(apierr.Invalid, "the session was closed")
		}
		return ctx.Err()
	}
	if err := prepare(pctx, recheck); err != nil {
		// A guard that closed the session also cancelled the write.
		if guardErr := guard(); guardErr != nil {
			return "", guardErr
		}
		return "", wrap(err)
	}
	prepared = true
	if err := guard(); err != nil {
		_ = c.sessions.Close(id)
		return "", err
	}
	return c.keepSession(id, clusterID, conn)
}

// attachSession waits until the container of req runs, then connects the
// session's terminal to its process.
func (c *Core) attachSession(ctx context.Context, conn *cluster.Conn, req ops.ExecRequest, image string, s *ops.Session) error {
	say := func(format string, args ...any) {
		c.emit(event.Event{Type: "session-data", SessionID: s.ID, Data: fmt.Sprintf(format, args...) + "\r\n"})
	}
	say("Waiting for container %s (%s) to start…", req.Container, image)
	err := c.waitRunning(ctx, conn, req, image)
	var exited *exitedError
	switch {
	case errors.As(err, &exited):
		err = c.showExit(ctx, conn, req, s, exited)
	case err == nil:
		say("Attached. Press Enter if you do not see a prompt.")
		var printed atomic.Bool
		err = c.attachFn(ctx, conn.REST, conn.Kube, req, s, func(chunk []byte) {
			printed.Store(true)
			c.emit(event.Event{Type: "session-data", SessionID: s.ID, Data: string(chunk)})
		})
		// A short command may end between the poll and the attach. Nothing
		// was printed then, and its log has it all.
		if err != nil && !printed.Load() && ctx.Err() == nil && !authFailure(err, conn.ExecAuth) {
			switch state := c.containerExit(ctx, conn, req); {
			case errors.As(state, &exited):
				err = c.showExit(ctx, conn, req, s, exited)
			case state != nil && authFailure(state, conn.ExecAuth):
				err = c.apiError(req.Cluster, conn, state)
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return c.sessionError(ctx, req.Cluster, conn, err)
}

// showExit shows the output of a container that ended before the terminal
// attached, as kubectl debug does.
func (c *Core) showExit(ctx context.Context, conn *cluster.Conn, req ops.ExecRequest, s *ops.Session, exited *exitedError) error {
	if err := c.showLogs(ctx, conn, req, s); err != nil {
		if authFailure(err, conn.ExecAuth) {
			return c.apiError(req.Cluster, conn, err)
		}
		return exited.apiError()
	}
	line := fmt.Sprintf("The container exited: %s (exit code %d).", exited.reason, exited.code)
	// A container that never started has no log: the message says why.
	if exited.message != "" {
		line += " " + exited.message
	}
	c.emit(event.Event{Type: "session-data", SessionID: s.ID, Data: line + "\r\n"})
	return nil
}

// containerExit reads the pod once: an *exitedError if req's container has
// ended, the read's error if it failed, else nil.
func (c *Core) containerExit(ctx context.Context, conn *cluster.Conn, req ops.ExecRequest) error {
	ctx, cancel := context.WithTimeout(ctx, confirmedApplyTimeout)
	defer cancel()
	pod, err := conn.Kube.CoreV1().Pods(req.Namespace).Get(ctx, req.Pod, metav1.GetOptions{})
	if err != nil {
		return err
	}
	for _, st := range slices.Concat(pod.Status.ContainerStatuses, pod.Status.EphemeralContainerStatuses) {
		if t := st.State.Terminated; st.Name == req.Container && t != nil {
			return &exitedError{reason: t.Reason, code: t.ExitCode, message: firstLine(t.Message)}
		}
	}
	return nil
}

// showLogs writes the container's log to the terminal.
func (c *Core) showLogs(ctx context.Context, conn *cluster.Conn, req ops.ExecRequest, s *ops.Session) error {
	tail := int64(exitedTailLines)
	return c.logsFn(ctx, conn.Kube, ops.LogsRequest{
		Cluster: req.Cluster, Namespace: req.Namespace, Pod: req.Pod, Container: req.Container, TailLines: &tail,
	}, func(lines []string) {
		c.emit(event.Event{Type: "session-data", SessionID: s.ID, Data: strings.Join(lines, "\r\n") + "\r\n"})
	}, ops.LogOptions{})
}

// exitedError reports a container that ended before the terminal attached.
type exitedError struct {
	reason, message string
	code            int32
}

func (e *exitedError) apiError() *apierr.Error {
	return apierr.New(apierr.Invalid, "the container exited before the terminal attached: %s (exit code %d) %s", e.reason, e.code, e.message)
}

func (e *exitedError) Error() string { return e.apiError().Error() }

// startFailures are the waiting reasons that will not clear soon.
var startFailures = []string{"CreateContainerConfigError", "CreateContainerError", "RunContainerError", "StartError"}

var pullFailures = []string{"ErrImagePull", "ImagePullBackOff", "InvalidImageName", "ErrImageNeverPull"}

// waitRunning polls the pod until req's container, ephemeral or not, runs.
// It gives up after shellStartTimeout, or at once when the container cannot
// start.
func (c *Core) waitRunning(ctx context.Context, conn *cluster.Conn, req ops.ExecRequest, image string) error {
	deadline := time.After(c.shellStartTimeout)
	tick := time.NewTicker(c.shellPoll)
	defer tick.Stop()
	last := ""
	for {
		callCtx, cancel := context.WithTimeout(ctx, confirmedApplyTimeout)
		pod, err := conn.Kube.CoreV1().Pods(req.Namespace).Get(callCtx, req.Pod, metav1.GetOptions{})
		cancel()
		switch {
		case err != nil && authFailure(err, conn.ExecAuth):
			// Polling again would run a credential plugin again.
			return c.apiError(req.Cluster, conn, err)
		case apierrors.IsNotFound(err), apierrors.IsForbidden(err):
			return apierr.FromK8s(err)
		case err != nil:
			last = "the pod cannot be read"
		default:
			for _, st := range slices.Concat(pod.Status.ContainerStatuses, pod.Status.EphemeralContainerStatuses) {
				if st.Name != req.Container {
					continue
				}
				switch w, t := st.State.Waiting, st.State.Terminated; {
				case st.State.Running != nil:
					return nil
				case t != nil:
					return &exitedError{reason: t.Reason, code: t.ExitCode, message: firstLine(t.Message)}
				case w != nil && slices.Contains(pullFailures, w.Reason):
					return apierr.New(apierr.Invalid, "cannot pull image %q: %s %s", image, w.Reason, firstLine(w.Message))
				case w != nil && slices.Contains(startFailures, w.Reason):
					return apierr.New(apierr.Invalid, "the container cannot start: %s %s", w.Reason, firstLine(w.Message))
				case w != nil:
					last = w.Reason
				}
			}
			if p := pod.Status.Phase; p == corev1.PodFailed || p == corev1.PodSucceeded {
				return apierr.New(apierr.Invalid, "the pod ended (%s %s) before the terminal attached", p, pod.Status.Reason)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			msg := fmt.Sprintf("the container did not start within %s", c.shellStartTimeout)
			if last = strings.TrimSpace(last); last != "" {
				msg += " (" + last + ")"
			}
			return apierr.New(apierr.Invalid, "%s", msg)
		case <-tick.C:
		}
	}
}
