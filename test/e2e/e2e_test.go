//go:build e2e

// Package e2e runs the real backend against a kind cluster: log streaming
// and exec through a real kubelet and container runtime, which envtest
// (API server and etcd only) cannot cover.
//
//	kind create cluster --config test/e2e/kind.yaml
//	make test-e2e
//
// The context defaults to kind-spar-e2e (SPAR_E2E_CONTEXT overrides it) and
// is read from $KUBECONFIG or ~/.kube/config.
package e2e

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/SeptBlast/spar/internal/cache"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/core"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/ops"
)

const busybox = "busybox:1.36"

// collector records session events.
type collector struct {
	mu     sync.Mutex
	events []event.Event
}

func (c *collector) emit(e event.Event) {
	if e.SessionID == "" {
		return
	}
	c.mu.Lock()
	c.events = append(c.events, e)
	c.mu.Unlock()
}

func (c *collector) session(id string) (lines []string, data string, closed *event.Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, e := range c.events {
		if e.SessionID != id {
			continue
		}
		switch e.Type {
		case "session-data":
			lines = append(lines, e.Lines...)
			data += e.Data
		case "session-closed":
			closed = &c.events[i]
		}
	}
	return lines, data, closed
}

type env struct {
	core *core.Core
	ev   *collector
	id   string
	kube kubernetes.Interface
	ns   string
}

// setup builds a Core over a one-context kubeconfig for the kind cluster,
// connects it, and creates a fresh namespace.
func setup(t *testing.T) *env {
	t.Helper()
	ctxName := os.Getenv("SPAR_E2E_CONTEXT")
	if ctxName == "" {
		ctxName = "kind-spar-e2e"
	}
	raw, err := clientcmd.NewDefaultClientConfigLoadingRules().Load()
	require.NoError(t, err)
	c, ok := raw.Contexts[ctxName]
	if !ok {
		t.Fatalf("context %q not found: run `kind create cluster --config test/e2e/kind.yaml` first", ctxName)
	}
	// Only the kind context: Spar never sees the user's other clusters.
	one := clientcmdapi.NewConfig()
	one.Contexts[ctxName] = c
	one.Clusters[c.Cluster] = raw.Clusters[c.Cluster]
	one.AuthInfos[c.AuthInfo] = raw.AuthInfos[c.AuthInfo]
	one.CurrentContext = ctxName
	kc := filepath.Join(t.TempDir(), "kubeconfig")
	require.NoError(t, clientcmd.WriteToFile(*one, kc))

	restCfg, err := clientcmd.BuildConfigFromFlags("", kc)
	require.NoError(t, err)
	kube, err := kubernetes.NewForConfig(restCfg)
	require.NoError(t, err)

	ev := &collector{}
	cfg := &config.Config{}
	clusters := cluster.NewManager(cfg, []string{kc}, ev.emit, cluster.ManagerOptions{})
	informers := cache.NewManager(func(id string) (*cluster.Conn, bool) { return clusters.Get(id) }, cache.Options{})
	co := core.New(core.Deps{Config: cfg, ConfigDir: t.TempDir(), Clusters: clusters, Cache: informers, Emit: ev.emit})
	t.Cleanup(func() { co.Shutdown(5 * time.Second) })
	require.NoError(t, co.ConnectCluster(context.Background(), ctxName))

	ns := fmt.Sprintf("spar-e2e-%d", time.Now().UnixNano())
	_, err = kube.CoreV1().Namespaces().Create(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, metav1.CreateOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = kube.CoreV1().Namespaces().Delete(context.Background(), ns, metav1.DeleteOptions{}) })
	return &env{core: co, ev: ev, id: ctxName, kube: kube, ns: ns}
}

// runPod starts a busybox pod running script and waits until it is Running.
func (e *env) runPod(t *testing.T, name, script string) {
	t.Helper()
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: corev1.PodSpec{
			TerminationGracePeriodSeconds: new(int64),
			// A restart would reset the scripts' counters the tests assert on.
			RestartPolicy: corev1.RestartPolicyNever,
			Containers:    []corev1.Container{{Name: "c", Image: busybox, Command: []string{"sh", "-c", script}}},
		},
	}
	_, err := e.kube.CoreV1().Pods(e.ns).Create(context.Background(), pod, metav1.CreateOptions{})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		p, err := e.kube.CoreV1().Pods(e.ns).Get(context.Background(), name, metav1.GetOptions{})
		return err == nil && p.Status.Phase == corev1.PodRunning
	}, 3*time.Minute, time.Second, "pod %s did not start (image pull?)", name)
}

func TestE2ELogsFollow(t *testing.T) {
	e := setup(t)
	e.runPod(t, "counter", `i=0; while true; do i=$((i+1)); echo "n=$i"; sleep 0.2; done`)

	id, err := e.core.OpenLogs(context.Background(), ops.LogsRequest{Cluster: e.id, Namespace: e.ns, Pod: "counter", Container: "c", Follow: true})
	require.NoError(t, err)
	defer func() { _ = e.core.CloseSession(context.Background(), id) }()

	var lines []string
	require.Eventually(t, func() bool {
		lines, _, _ = e.ev.session(id)
		return len(lines) >= 10
	}, time.Minute, 200*time.Millisecond)

	prev := 0
	for _, l := range lines {
		n, err := strconv.Atoi(strings.TrimPrefix(l, "n="))
		require.NoError(t, err, "unexpected line %q", l)
		require.Greater(t, n, prev, "lines out of order: %v", lines)
		prev = n
	}
}

// openShell opens an exec session with the default command (bash, then sh).
func (e *env) openShell(t *testing.T, pod string) string {
	t.Helper()
	id, err := e.core.OpenExec(context.Background(), ops.ExecRequest{Cluster: e.id, Namespace: e.ns, Pod: pod, Container: "c"})
	require.NoError(t, err)
	return id
}

func TestE2EExecEcho(t *testing.T) {
	e := setup(t)
	e.runPod(t, "shell", "sleep 3600")
	id := e.openShell(t, "shell")

	require.NoError(t, e.core.SessionInput(context.Background(), id, "echo spar-$((1+1))-ok\n"))
	require.Eventually(t, func() bool {
		_, data, _ := e.ev.session(id)
		return strings.Contains(data, "spar-2-ok") // only the output, not the echoed command
	}, 30*time.Second, 100*time.Millisecond)

	require.NoError(t, e.core.CloseSession(context.Background(), id))
	require.Eventually(t, func() bool {
		_, _, closed := e.ev.session(id)
		return closed != nil
	}, 10*time.Second, 100*time.Millisecond)
	_, _, closed := e.ev.session(id)
	require.Nil(t, closed.Error, "closing a session is not an error")
}

func TestE2EExecBashFallback(t *testing.T) {
	e := setup(t)
	e.runPod(t, "nobash", "sleep 3600")
	// busybox has no bash: the session must fall back to /bin/sh, not fail.
	id := e.openShell(t, "nobash")
	defer func() { _ = e.core.CloseSession(context.Background(), id) }()

	require.NoError(t, e.core.SessionInput(context.Background(), id, "echo shell=$0 done-$((40+2))\n"))
	require.Eventually(t, func() bool {
		_, data, _ := e.ev.session(id)
		return strings.Contains(data, "done-42")
	}, 30*time.Second, 100*time.Millisecond)
	_, data, closed := e.ev.session(id)
	require.Nil(t, closed, "session ended early: %+v", closed)
	require.Contains(t, data, "shell=/bin/sh done-42", "the fallback shell ran the input")
}

// A Service forward reaches a ready backing pod over a real kubelet, and
// keeps its local port when that pod is replaced.
func TestE2EPortForwardService(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	script := `mkdir -p /www && hostname > /www/index.html && httpd -f -p 8080 -h /www`
	mk := func(name string) {
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"app": "web"}},
			Spec: corev1.PodSpec{
				TerminationGracePeriodSeconds: new(int64),
				RestartPolicy:                 corev1.RestartPolicyNever,
				Containers: []corev1.Container{{
					Name: "c", Image: busybox, Command: []string{"sh", "-c", script},
					Ports:          []corev1.ContainerPort{{Name: "http", ContainerPort: 8080}},
					ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(8080)}}, PeriodSeconds: 1},
				}},
			},
		}
		_, err := e.kube.CoreV1().Pods(e.ns).Create(ctx, pod, metav1.CreateOptions{})
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			p, err := e.kube.CoreV1().Pods(e.ns).Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				return false
			}
			for _, c := range p.Status.Conditions {
				if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
					return true
				}
			}
			return false
		}, 90*time.Second, 500*time.Millisecond, "pod %s not ready", name)
	}
	_, err := e.kube.CoreV1().Services(e.ns).Create(ctx, &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{"app": "web"},
			Ports:    []corev1.ServicePort{{Port: 80, TargetPort: intstr.FromString("http")}},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	mk("web-1")

	f, err := e.core.StartPortForward(ctx, ops.PortForwardRequest{Cluster: e.id, Namespace: e.ns, Kind: "service", Name: "web", Port: 80})
	require.NoError(t, err)
	t.Cleanup(func() { _ = e.core.StopPortForward(ctx, f.ID) })
	require.Equal(t, "web-1", f.Pod)
	get := func() (string, error) {
		resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", f.LocalPort))
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		return strings.TrimSpace(string(b)), err
	}
	body, err := get()
	require.NoError(t, err)
	require.Equal(t, "web-1", body)

	// Replace the backing pod: the forward follows it on the same port.
	mk("web-2")
	require.NoError(t, e.kube.CoreV1().Pods(e.ns).Delete(ctx, "web-1", metav1.DeleteOptions{GracePeriodSeconds: new(int64)}))
	require.Eventually(t, func() bool {
		b, err := get()
		return err == nil && b == "web-2"
	}, 60*time.Second, 500*time.Millisecond, "forward did not move to web-2")

	require.NoError(t, e.core.StopPortForward(ctx, f.ID))
	_, err = get()
	require.Error(t, err, "local port is closed after Stop")
}
