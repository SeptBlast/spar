package forward

import (
	"cmp"
	"context"
	"slices"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/SeptBlast/spar/internal/apierr"
)

// Resolve picks the pod and pod port behind t, keeping prefer's pod while it
// is ready, or while it merely exists and no other pod is ready. Errors the API
// server returned are passed on as they are.
func Resolve(ctx context.Context, kube kubernetes.Interface, t Target, prefer Backend) (Backend, error) {
	switch t.Kind {
	case KindPod:
		return resolvePod(ctx, kube, t)
	case KindService:
		return resolveService(ctx, kube, t, prefer)
	case KindDeployment, KindStatefulSet:
		return resolveWorkload(ctx, kube, t, prefer)
	}
	return Backend{}, apierr.New(apierr.Invalid, "cannot forward to a %q", t.Kind)
}

func resolvePod(ctx context.Context, kube kubernetes.Interface, t Target) (Backend, error) {
	pod, err := kube.CoreV1().Pods(t.Namespace).Get(ctx, t.Name, metav1.GetOptions{})
	if err != nil {
		return Backend{}, err
	}
	if pod.DeletionTimestamp != nil || pod.Status.Phase != corev1.PodRunning {
		return Backend{}, apierr.New(apierr.NotFound, "pod %s is not running", t.Name)
	}
	return podBackend(pod, t.Port)
}

// podBackend maps port, a number or a container port name, on pod.
func podBackend(pod *corev1.Pod, port string) (Backend, error) {
	b := Backend{Pod: pod.Name, UID: pod.UID}
	if n, err := strconv.Atoi(port); err == nil {
		if n < 1 || n > 65535 {
			return Backend{}, apierr.New(apierr.Invalid, "port %d is out of range", n)
		}
		b.Port = n
		return b, nil
	}
	for _, c := range slices.Concat(pod.Spec.Containers, pod.Spec.InitContainers) {
		for _, p := range c.Ports {
			if p.Name == port && (p.Protocol == "" || p.Protocol == corev1.ProtocolTCP) {
				b.Port = int(p.ContainerPort)
				return b, nil
			}
		}
	}
	return Backend{}, apierr.New(apierr.Invalid, "pod %s has no TCP port named %q", pod.Name, port)
}

// servicePort is the TCP port of svc called, or numbered, port.
func servicePort(svc *corev1.Service, port string) (corev1.ServicePort, error) {
	n, numErr := strconv.Atoi(port)
	for _, p := range svc.Spec.Ports {
		if numErr == nil && int(p.Port) != n || numErr != nil && p.Name != port {
			continue
		}
		if p.Protocol != "" && p.Protocol != corev1.ProtocolTCP {
			continue
		}
		return p, nil
	}
	return corev1.ServicePort{}, apierr.New(apierr.Invalid, "service %s has no TCP port %q", svc.Name, port)
}

// resolveService goes through the EndpointSlices: they list the ready pods
// and, per slice, the number each Service port (named targetPort included)
// reaches.
func resolveService(ctx context.Context, kube kubernetes.Interface, t Target, prefer Backend) (Backend, error) {
	svc, err := kube.CoreV1().Services(t.Namespace).Get(ctx, t.Name, metav1.GetOptions{})
	if err != nil {
		return Backend{}, err
	}
	if svc.Spec.Type == corev1.ServiceTypeExternalName {
		return Backend{}, apierr.New(apierr.Invalid, "service %s is an ExternalName service and has no pods to forward to", t.Name)
	}
	sp, err := servicePort(svc, t.Port)
	if err != nil {
		return Backend{}, err
	}
	slicesList, err := kube.DiscoveryV1().EndpointSlices(t.Namespace).List(ctx, metav1.ListOptions{
		LabelSelector: discoveryv1.LabelServiceName + "=" + t.Name,
	})
	if err != nil {
		return Backend{}, err
	}
	var eligible, unready []Backend
	for _, s := range slicesList.Items {
		port := 0
		for _, p := range s.Ports {
			name := ""
			if p.Name != nil {
				name = *p.Name
			}
			if name == sp.Name && p.Port != nil {
				port = int(*p.Port)
			}
		}
		if port == 0 {
			continue
		}
		for _, e := range s.Endpoints {
			ready := e.Conditions.Ready == nil || *e.Conditions.Ready
			terminating := e.Conditions.Terminating != nil && *e.Conditions.Terminating
			if terminating || e.TargetRef == nil || e.TargetRef.Kind != "Pod" {
				continue
			}
			b := Backend{Pod: e.TargetRef.Name, UID: e.TargetRef.UID, Port: port}
			if ready {
				eligible = append(eligible, b)
			} else {
				unready = append(unready, b)
			}
		}
	}
	return pick(eligible, unready, prefer, "no ready pod backs service "+t.Name)
}

// resolveWorkload picks a ready pod matched by the workload's selector.
func resolveWorkload(ctx context.Context, kube kubernetes.Interface, t Target, prefer Backend) (Backend, error) {
	var selector *metav1.LabelSelector
	if t.Kind == KindDeployment {
		d, err := kube.AppsV1().Deployments(t.Namespace).Get(ctx, t.Name, metav1.GetOptions{})
		if err != nil {
			return Backend{}, err
		}
		selector = d.Spec.Selector
	} else {
		s, err := kube.AppsV1().StatefulSets(t.Namespace).Get(ctx, t.Name, metav1.GetOptions{})
		if err != nil {
			return Backend{}, err
		}
		selector = s.Spec.Selector
	}
	sel, err := metav1.LabelSelectorAsSelector(selector)
	if err != nil || sel.Empty() {
		return Backend{}, apierr.New(apierr.Invalid, "%s %s has no usable selector", t.Kind, t.Name)
	}
	pods, err := kube.CoreV1().Pods(t.Namespace).List(ctx, metav1.ListOptions{LabelSelector: sel.String()})
	if err != nil {
		return Backend{}, err
	}
	var eligible, unready []Backend
	var portErr error
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.DeletionTimestamp != nil {
			continue
		}
		b, err := podBackend(p, t.Port)
		if err != nil {
			portErr = err
			continue
		}
		if podReady(p) {
			eligible = append(eligible, b)
		} else {
			unready = append(unready, b)
		}
	}
	b, err := pick(eligible, unready, prefer, "no ready pod belongs to "+t.Kind+" "+t.Name)
	// With nothing to use, a pod lacking the port is the better explanation.
	if err != nil && portErr != nil {
		return Backend{}, portErr
	}
	return b, err
}

func podReady(p *corev1.Pod) bool {
	return slices.ContainsFunc(p.Status.Conditions, func(c corev1.PodCondition) bool {
		return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
	})
}

// pick returns prefer's pod when it is ready, else the first ready one by
// name. With none ready, the very pod of prefer is kept: a readiness flap must
// not cut working connections.
func pick(eligible, unready []Backend, prefer Backend, none string) (Backend, error) {
	named := func(b Backend) bool { return b.Pod == prefer.Pod }
	if i := slices.IndexFunc(eligible, named); i >= 0 {
		return eligible[i], nil
	}
	if len(eligible) > 0 {
		return slices.MinFunc(eligible, func(a, b Backend) int { return cmp.Compare(a.Pod, b.Pod) }), nil
	}
	if i := slices.IndexFunc(unready, func(b Backend) bool { return named(b) && b.UID == prefer.UID }); i >= 0 {
		return unready[i], nil
	}
	return Backend{}, apierr.New(apierr.NotFound, "%s", none)
}
