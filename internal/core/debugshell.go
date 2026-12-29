package core

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	utilrand "k8s.io/apimachinery/pkg/util/rand"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/stream"
)

const debugContainerPrefix = "spar-debug-"

// OpenDebug adds an ephemeral debug container to a pod and opens a terminal
// attached to it; output arrives as session-data events. The container stays
// in the pod spec until the pod is deleted. Every call is audited.
func (c *Core) OpenDebug(ctx context.Context, req ops.DebugRequest) (id string, err error) {
	page := c.pageGen()
	image := req.Image
	if image == "" {
		image = imageOrDefault(c.clusters.Config().DebugImage)
	}
	ref := stream.ObjectRef{Cluster: req.Cluster, GVR: podsGVR, Namespace: req.Namespace, Name: req.Pod}
	defer func() {
		e := auditEntry("debug", ref)
		e.Container, e.Command = req.Target, req.Command
		e.Detail = "image=" + clip(image, maxImageRef)
		c.recordEntry(e, err)
	}()
	guard := func() error {
		if c.tags(req.Cluster).ReadOnly {
			return apierr.New(apierr.Forbidden, readOnlyMessage)
		}
		return nil
	}
	conn, err := c.writeConn(ctx, req.Cluster)
	if err != nil {
		return "", err
	}
	if req.Namespace == "" || req.Pod == "" {
		return "", apierr.New(apierr.Invalid, "namespace and pod are required")
	}
	if err := validImage(image); err != nil {
		return "", err
	}
	if conn.REST == nil {
		return "", apierr.New(apierr.Internal, "cluster %q has no REST config", req.Cluster)
	}
	container := debugContainerPrefix + utilrand.String(5)
	exec := ops.ExecRequest{Cluster: req.Cluster, Namespace: req.Namespace, Pod: req.Pod, Container: container}
	return c.openGated(ctx, page, req.Cluster, ops.KindDebug, conn, guard,
		func(ctx context.Context, recheck func() error) error {
			return c.addDebugContainer(ctx, conn, req, container, image, recheck)
		},
		func(sctx context.Context, s *ops.Session, prepared bool) error {
			if !prepared {
				return nil
			}
			return c.attachSession(sctx, conn, exec, image, s)
		})
}

// addDebugContainer appends the container through pods/ephemeralcontainers.
func (c *Core) addDebugContainer(ctx context.Context, conn *cluster.Conn, req ops.DebugRequest, name, image string, recheck func() error) error {
	pods := conn.Kube.CoreV1().Pods(req.Namespace)
	pod, err := pods.Get(ctx, req.Pod, metav1.GetOptions{})
	if err != nil {
		return c.apiError(req.Cluster, conn, err)
	}
	if req.Target != "" && !slices.ContainsFunc(pod.Spec.Containers, func(cn corev1.Container) bool { return cn.Name == req.Target }) &&
		!slices.ContainsFunc(pod.Spec.InitContainers, func(cn corev1.Container) bool { return cn.Name == req.Target }) {
		return apierr.New(apierr.Invalid, "the pod has no container %q", req.Target)
	}
	patch, err := json.Marshal(map[string]any{"spec": map[string]any{"ephemeralContainers": []corev1.EphemeralContainer{{
		EphemeralContainerCommon: corev1.EphemeralContainerCommon{
			Name: name, Image: image, Command: req.Command,
			// StdinOnce: the process ends when the terminal closes.
			Stdin: true, StdinOnce: true, TTY: true,
			TerminationMessagePolicy: corev1.TerminationMessageReadFile,
		},
		TargetContainerName: req.Target,
	}}}})
	if err != nil {
		return apierr.New(apierr.Internal, "encode patch: %v", err)
	}
	if err := recheck(); err != nil {
		return err
	}
	_, err = pods.Patch(ctx, req.Pod, types.StrategicMergePatchType, patch, metav1.PatchOptions{}, "ephemeralcontainers")
	if err != nil {
		// The pod was just read, so a missing subresource is the cluster's.
		if apierrors.IsNotFound(err) || apierrors.IsMethodNotSupported(err) || strings.Contains(err.Error(), "ephemeral containers are disabled") {
			return apierr.New(apierr.Invalid, "this cluster does not support debug (ephemeral) containers")
		}
		return c.apiError(req.Cluster, conn, err)
	}
	return nil
}
