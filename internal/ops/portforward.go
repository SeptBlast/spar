package ops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/httpstream" //nolint:staticcheck // client-go v0.37 portforward and spdy still take this type
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"

	"github.com/SeptBlast/spar/internal/apierr"
)

// PortForwardRequest asks to forward a local port to a pod port, or to a
// Service port (resolved to a ready backing pod, re-resolved on loss).
// LocalPort 0 picks a free port.
type PortForwardRequest struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"` // "pod" or "service"
	Name      string `json:"name"`
	Port      int    `json:"port"`
	LocalPort int    `json:"localPort"`
}

// PortForward is a running forward. State is "active", "reconnecting" (the
// target went away; Message says why) or "stopped".
type PortForward struct {
	ID        string `json:"id"`
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Port      int    `json:"port"`
	LocalPort int    `json:"localPort"`
	Pod       string `json:"pod"`
	State     string `json:"state"`
	Message   string `json:"message,omitempty"`
}

const (
	pfReadyTimeout = 15 * time.Second
	pfBackoffMin   = time.Second
	pfBackoffMax   = 15 * time.Second
)

// target is where one attempt forwards to.
type target struct {
	pod  string
	port int
}

// pfDialFunc runs one forward from local to t: it sends the bound local
// port on ready, then runs until the connection ends or stop is closed.
// Tests replace it.
type pfDialFunc func(ctx context.Context, t target, local int, ready chan<- int, stop <-chan struct{}) error

// PortForwards runs the port forwards of every cluster. Local ports are
// bound on 127.0.0.1 only.
type PortForwards struct {
	emit func(PortForward)

	mu      sync.Mutex
	entries map[string]*pfEntry
}

type pfEntry struct {
	info   PortForward
	cancel context.CancelFunc
	done   chan struct{}
}

// NewPortForwards returns a registry that reports later state changes
// (reconnecting, active again, stopped) to emit.
func NewPortForwards(emit func(PortForward)) *PortForwards {
	return &PortForwards{emit: emit, entries: map[string]*pfEntry{}}
}

// Start resolves the target, binds the local port and forwards. It returns
// once the first connection is ready, or its error. Later losses reconnect
// (with backoff, re-resolving a Service's pod) until Stop.
func (p *PortForwards) Start(ctx context.Context, cfg *rest.Config, kube kubernetes.Interface, req PortForwardRequest) (PortForward, error) {
	return p.start(ctx, req, func(ctx context.Context) (target, error) { return resolveTarget(ctx, kube, req) }, spdyDial(cfg, kube, req.Namespace))
}

func (p *PortForwards) start(parent context.Context, req PortForwardRequest, resolve func(context.Context) (target, error), dial pfDialFunc) (PortForward, error) {
	if req.Namespace == "" || req.Name == "" || req.Port < 1 || req.Port > 65535 || req.LocalPort < 0 || req.LocalPort > 65535 {
		return PortForward{}, apierr.New(apierr.Invalid, "namespace, name and a port 1-65535 are required")
	}
	if req.Kind != "pod" && req.Kind != "service" {
		return PortForward{}, apierr.New(apierr.Invalid, "kind must be pod or service")
	}
	id := newID()
	ctx, cancel := context.WithCancel(parent)
	e := &pfEntry{
		info:   PortForward{ID: id, Cluster: req.Cluster, Namespace: req.Namespace, Kind: req.Kind, Name: req.Name, Port: req.Port, LocalPort: req.LocalPort},
		cancel: cancel,
		done:   make(chan struct{}),
	}
	// Registered before it runs, so a reconnect event never names an
	// unknown forward; removed again if the first attempt fails.
	p.mu.Lock()
	p.entries[id] = e
	p.mu.Unlock()
	drop := func() {
		cancel()
		<-e.done
		p.mu.Lock()
		delete(p.entries, id)
		p.mu.Unlock()
	}

	first := make(chan error, 1)
	go func() {
		defer close(e.done)
		p.run(ctx, e, resolve, dial, first)
	}()
	select {
	case err := <-first:
		if err != nil {
			drop()
			return PortForward{}, err
		}
	case <-time.After(pfReadyTimeout):
		drop()
		return PortForward{}, apierr.New(apierr.Unreachable, "port forward did not become ready in %s", pfReadyTimeout)
	}
	p.mu.Lock()
	info := e.info
	p.mu.Unlock()
	return info, nil
}

// run keeps the forward up: resolve, forward, and after a loss back off and
// resolve again. The first attempt's result goes to first; later states
// are emitted.
func (p *PortForwards) run(ctx context.Context, e *pfEntry, resolve func(context.Context) (target, error), dial pfDialFunc, first chan<- error) {
	backoff := pfBackoffMin
	started := false
	for {
		err := p.attempt(ctx, e, resolve, dial, func() {
			backoff = pfBackoffMin
			if !started {
				started = true
				first <- nil
			} else {
				p.publish(e)
			}
		})
		if ctx.Err() != nil {
			return
		}
		if !started {
			first <- err
			return
		}
		p.mu.Lock()
		e.info.State, e.info.Message = "reconnecting", apierr.As(err).Message
		p.mu.Unlock()
		p.publish(e)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, pfBackoffMax)
	}
}

func (p *PortForwards) attempt(ctx context.Context, e *pfEntry, resolve func(context.Context) (target, error), dial pfDialFunc, onReady func()) error {
	t, err := resolve(ctx)
	if err != nil {
		return err
	}
	p.mu.Lock()
	local := e.info.LocalPort
	p.mu.Unlock()
	ready := make(chan int, 1)
	stop := make(chan struct{})
	defer close(stop) // ends the dialer's watcher whatever way this attempt ends
	errc := make(chan error, 1)
	go func() { errc <- dial(ctx, t, local, ready, stop) }()
	select {
	case port := <-ready:
		p.mu.Lock()
		// The first bound port is kept for every reconnect.
		e.info.LocalPort, e.info.Pod, e.info.State, e.info.Message = port, t.pod, "active", ""
		p.mu.Unlock()
		onReady()
	case err := <-errc:
		return orLost(err)
	case <-ctx.Done():
		dialErr := <-errc // wait for the dialer, which stops on ctx too
		_ = dialErr       // moot once cancelled
		return ctx.Err()
	}
	select {
	case err := <-errc:
		return orLost(err)
	case <-ctx.Done():
		dialErr := <-errc // wait for the dialer, which stops on ctx too
		_ = dialErr       // moot once cancelled
		return ctx.Err()
	}
}

func orLost(err error) error {
	if err == nil {
		return apierr.New(apierr.Unreachable, "connection to the pod ended")
	}
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return ae
	}
	return apierr.New(apierr.Unreachable, "%v", err)
}

func (p *PortForwards) publish(e *pfEntry) {
	p.mu.Lock()
	info := e.info
	p.mu.Unlock()
	if p.emit != nil {
		p.emit(info)
	}
}

// Stop ends one forward and frees its local port.
func (p *PortForwards) Stop(id string) error {
	p.mu.Lock()
	e := p.entries[id]
	delete(p.entries, id)
	p.mu.Unlock()
	if e == nil {
		return apierr.New(apierr.NotFound, "port forward %q not found", id)
	}
	e.cancel()
	<-e.done
	p.mu.Lock()
	e.info.State, e.info.Message = "stopped", ""
	p.mu.Unlock()
	p.publish(e)
	return nil
}

// StopCluster ends every forward of a cluster (it was disconnected).
func (p *PortForwards) StopCluster(cluster string) {
	for _, f := range p.List() {
		if f.Cluster == cluster {
			_ = p.Stop(f.ID)
		}
	}
}

// StopAll ends every forward (shutdown).
func (p *PortForwards) StopAll() {
	for _, f := range p.List() {
		_ = p.Stop(f.ID)
	}
}

// List returns the running forwards by cluster, namespace, name and port.
func (p *PortForwards) List() []PortForward {
	p.mu.Lock()
	out := make([]PortForward, 0, len(p.entries))
	for _, e := range p.entries {
		out = append(out, e.info)
	}
	p.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Cluster != b.Cluster {
			return a.Cluster < b.Cluster
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Port < b.Port
	})
	return out
}

// resolveTarget finds the pod and container port to forward to. A pod is
// used as is; a Service maps its port to the targetPort and picks a
// running, ready pod matching its selector.
func resolveTarget(ctx context.Context, kube kubernetes.Interface, req PortForwardRequest) (target, error) {
	if req.Kind == "pod" {
		pod, err := kube.CoreV1().Pods(req.Namespace).Get(ctx, req.Name, metav1.GetOptions{})
		if err != nil {
			return target{}, apierr.FromK8s(err)
		}
		if pod.Status.Phase != corev1.PodRunning {
			return target{}, apierr.New(apierr.Unreachable, "pod %s is %s", pod.Name, pod.Status.Phase)
		}
		return target{pod: pod.Name, port: req.Port}, nil
	}
	svc, err := kube.CoreV1().Services(req.Namespace).Get(ctx, req.Name, metav1.GetOptions{})
	if err != nil {
		return target{}, apierr.FromK8s(err)
	}
	var sp *corev1.ServicePort
	for i := range svc.Spec.Ports {
		if int(svc.Spec.Ports[i].Port) == req.Port {
			sp = &svc.Spec.Ports[i]
		}
	}
	if sp == nil {
		return target{}, apierr.New(apierr.Invalid, "service %s has no port %d", svc.Name, req.Port)
	}
	if len(svc.Spec.Selector) == 0 {
		return target{}, apierr.New(apierr.Invalid, "service %s has no selector, so no pod to forward to", svc.Name)
	}
	pods, err := kube.CoreV1().Pods(req.Namespace).List(ctx, metav1.ListOptions{LabelSelector: labels.SelectorFromSet(svc.Spec.Selector).String()})
	if err != nil {
		return target{}, apierr.FromK8s(err)
	}
	sort.Slice(pods.Items, func(i, j int) bool { return pods.Items[i].Name < pods.Items[j].Name })
	for i := range pods.Items {
		pod := &pods.Items[i]
		if pod.DeletionTimestamp != nil || pod.Status.Phase != corev1.PodRunning || !podReady(pod) {
			continue
		}
		if port, ok := containerPort(pod, sp.TargetPort, int(sp.Port)); ok {
			return target{pod: pod.Name, port: port}, nil
		}
	}
	return target{}, apierr.New(apierr.Unreachable, "service %s has no ready pod", svc.Name)
}

func podReady(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// containerPort maps a Service targetPort (number, name, or unset meaning
// the service port) to the pod's container port.
func containerPort(p *corev1.Pod, tp intstr.IntOrString, svcPort int) (int, bool) {
	switch {
	case tp.Type == intstr.String && tp.StrVal != "":
		for _, c := range p.Spec.Containers {
			for _, cp := range c.Ports {
				if cp.Name == tp.StrVal {
					return int(cp.ContainerPort), true
				}
			}
		}
		return 0, false
	case tp.IntValue() > 0:
		return tp.IntValue(), true
	default:
		return svcPort, true
	}
}

// spdyDial forwards through the API server like kubectl: WebSockets,
// falling back to SPDY on servers that cannot upgrade.
func spdyDial(cfg *rest.Config, kube kubernetes.Interface, namespace string) pfDialFunc {
	return func(ctx context.Context, t target, local int, ready chan<- int, stop <-chan struct{}) error {
		u := kube.CoreV1().RESTClient().Post().Resource("pods").Namespace(namespace).Name(t.pod).SubResource("portforward").URL()
		tr, upgrader, err := spdy.RoundTripperFor(cfg)
		if err != nil {
			return apierr.New(apierr.Internal, "port forward transport: %v", err)
		}
		dialer := httpstream.Dialer(spdy.NewDialer(upgrader, &http.Client{Transport: tr}, http.MethodPost, u))
		if ws, err := portforward.NewSPDYOverWebsocketDialer(u, cfg); err == nil {
			dialer = portforward.NewFallbackDialer(ws, dialer, func(err error) bool {
				return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
			})
		}
		readyCh := make(chan struct{})
		stopCh := make(chan struct{})
		go func() {
			select {
			case <-stop:
			case <-ctx.Done():
			}
			close(stopCh)
		}()
		fw, err := portforward.NewOnAddresses(dialer, []string{"127.0.0.1"}, []string{fmt.Sprintf("%d:%d", local, t.port)}, stopCh, readyCh, io.Discard, io.Discard)
		if err != nil {
			return apierr.New(apierr.Invalid, "port forward: %v", err)
		}
		go func() {
			select {
			case <-readyCh:
				if ports, err := fw.GetPorts(); err == nil && len(ports) > 0 {
					ready <- int(ports[0].Local)
				}
			case <-stopCh:
			}
		}()
		if err := fw.ForwardPorts(); err != nil {
			return apierr.New(apierr.Unreachable, "%v", err)
		}
		return nil
	}
}
