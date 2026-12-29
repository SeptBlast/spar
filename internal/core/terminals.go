package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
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

// openGated registers a terminal session of kind before prepare changes the
// cluster, so the session cap and a concurrent guard change apply to it. run
// is the session; prepared reports that prepare succeeded. guard is checked
// again after registration: a concurrent tag change either is seen there or
// finds the session to close.
func (c *Core) openGated(clusterID, kind string, conn *cluster.Conn, guard, prepare func() error,
	run func(ctx context.Context, s *ops.Session, prepared bool) error,
) (string, error) {
	ready := make(chan bool, 1)
	prepared := false
	defer func() { ready <- prepared }()
	id, err := c.sessions.Start(c.ctx, clusterID, kind, func(sctx context.Context, s *ops.Session) error {
		return run(sctx, s, <-ready)
	})
	if err != nil {
		return "", wrap(err)
	}
	if err := prepare(); err != nil {
		return "", err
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
		// A short command: show what it printed, as kubectl debug does.
		if logErr := c.showLogs(ctx, conn, req, s); logErr != nil {
			err = exited.apiError()
		} else {
			line := fmt.Sprintf("The container exited: %s (exit code %d).", exited.reason, exited.code)
			// A container that never started has no log: the message says why.
			if exited.message != "" {
				line += " " + exited.message
			}
			say("%s", line)
			err = nil
		}
	case err == nil:
		say("Attached. Press Enter if you do not see a prompt.")
		err = c.attachFn(ctx, conn.REST, conn.Kube, req, s, func(chunk []byte) {
			c.emit(event.Event{Type: "session-data", SessionID: s.ID, Data: string(chunk)})
		})
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return c.sessionError(ctx, req.Cluster, conn, err)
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
		case apierrors.IsNotFound(err), apierrors.IsForbidden(err), apierrors.IsUnauthorized(err):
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
