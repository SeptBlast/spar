//go:build envtest

// Package envtest runs the real backend (core API, cluster manager, informer
// cache and hub) against a kube-apiserver and etcd started by envtest.
package envtest

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/cache"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/core"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/resources"
)

var (
	testEnv   *envtest.Environment
	adminCfg  *rest.Config
	adminKube kubernetes.Interface
)

var podsGVR = resources.GVR{Version: "v1", Resource: "pods"}

func TestMain(m *testing.M) { os.Exit(run(m)) }

// run owns the envtest lifecycle so the deferred Stop runs even if m.Run panics.
func run(m *testing.M) int {
	// As in core.Bootstrap: must precede any client construction.
	if _, set := os.LookupEnv("KUBE_FEATURE_WatchListClient"); !set {
		_ = os.Setenv("KUBE_FEATURE_WatchListClient", "true")
	}
	testEnv = &envtest.Environment{}
	cfg, err := testEnv.Start()
	if err != nil {
		fmt.Fprintln(os.Stderr, "envtest start:", err)
		return 1
	}
	defer func() {
		if err := testEnv.Stop(); err != nil {
			fmt.Fprintln(os.Stderr, "envtest stop:", err)
		}
	}()
	adminCfg = cfg
	// Quiet client-side throttling for bulk creation; the server is local.
	adminCfg.QPS, adminCfg.Burst = 1000, 2000
	adminKube, err = kubernetes.NewForConfig(adminCfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "kube client:", err)
		return 1
	}
	return m.Run()
}

// collector records every event the backend emits.
type collector struct {
	mu     sync.Mutex
	events []event.Event
}

func (c *collector) emit(e event.Event) {
	c.mu.Lock()
	c.events = append(c.events, e)
	c.mu.Unlock()
}

// find returns the first event for sub of the given type at or after index
// from, and the index just past it.
func (c *collector) find(sub, typ string, from int) (event.Event, int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := from; i < len(c.events); i++ {
		if e := c.events[i]; e.SubID == sub && e.Type == typ {
			return e, i + 1, true
		}
	}
	return event.Event{}, from, false
}

// kubeconfigFromREST writes cfg out as a kubeconfig with a single context.
func kubeconfigFromREST(t testing.TB, cfg *rest.Config, name string) string {
	t.Helper()
	kc := clientcmdapi.NewConfig()
	kc.Clusters[name] = &clientcmdapi.Cluster{Server: cfg.Host, CertificateAuthorityData: cfg.CAData}
	kc.AuthInfos[name] = &clientcmdapi.AuthInfo{
		ClientCertificateData: cfg.CertData, ClientKeyData: cfg.KeyData, Token: cfg.BearerToken,
	}
	kc.Contexts[name] = &clientcmdapi.Context{Cluster: name, AuthInfo: name}
	kc.CurrentContext = name
	path := filepath.Join(t.TempDir(), name+".kubeconfig")
	require.NoError(t, clientcmd.WriteToFile(*kc, path))
	return path
}

// backendOpts tunes newBackend.
type backendOpts struct {
	grace time.Duration
	tags  config.ClusterTags
	// watchList is cache.Options.WatchList.
	watchList bool
	// wrap, when set, wraps the HTTP transport of the backend's clients.
	wrap func(http.RoundTripper) http.RoundTripper
	// audit, when set, is the audit log.
	audit audit.Logger
	// degradeOnForbidden marks the cluster degraded when an informer is
	// refused, as core.Bootstrap does.
	degradeOnForbidden bool
}

type backend struct {
	core *core.Core
	ev   *collector
	id   string
}

// newBackend builds a Core over the kubeconfig at path the real way: a
// cluster.Manager with no Connector, so the real client build and /version
// probe run.
func newBackend(t testing.TB, kubeconfig, id string, o backendOpts) *backend {
	t.Helper()
	ev := &collector{}
	cfg := &config.Config{Clusters: map[string]config.ClusterTags{}}
	if o.tags != (config.ClusterTags{}) {
		cfg.Clusters[id] = o.tags
	}
	clusters := cluster.NewManager(cfg, []string{kubeconfig}, ev.emit, cluster.ManagerOptions{WrapTransport: o.wrap})
	opts := cache.Options{Grace: o.grace, WatchList: o.watchList,
		OnAuthError: func(cid string, conn *cluster.Conn, err error) { clusters.MarkAuthExpired(cid, conn, err.Error()) }}
	if o.degradeOnForbidden {
		opts.OnForbidden = func(cid string, _ *cluster.Conn, gvr resources.GVR, _ error) {
			clusters.MarkDegraded(cid, "access denied to "+gvr.Resource)
		}
	}
	informers := cache.NewManager(func(cid string) (*cluster.Conn, bool) { return clusters.Get(cid) }, opts)
	c := core.New(core.Deps{
		Config: cfg, ConfigDir: t.TempDir(), Clusters: clusters, Cache: informers, Emit: ev.emit, Audit: o.audit,
	})
	t.Cleanup(func() { c.Shutdown(5 * time.Second) })
	require.NoError(t, c.ConnectCluster(context.Background(), id))
	return &backend{core: c, ev: ev, id: id}
}

// adminBackend is a backend over the envtest admin credentials.
func adminBackend(t testing.TB, o backendOpts) *backend {
	t.Helper()
	return newBackend(t, kubeconfigFromREST(t, adminCfg, "admin"), "admin", o)
}

var nsSeq atomic.Int64

// createNamespace creates a namespace named base, or base-N when base is
// already taken (envtest runs no namespace controller, so deleted namespaces
// stay Terminating and names cannot be reused, e.g. under -count=2). It
// returns the name actually used and deletes it on cleanup.
func createNamespace(t testing.TB, base string) string {
	t.Helper()
	name := base
	for {
		_, err := adminKube.CoreV1().Namespaces().Create(context.Background(),
			&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}, metav1.CreateOptions{})
		if err == nil {
			break
		}
		require.True(t, apierrors.IsAlreadyExists(err), "create namespace %s: %v", name, err)
		name = fmt.Sprintf("%s-%d", base, nsSeq.Add(1))
	}
	t.Cleanup(func() {
		_ = adminKube.CoreV1().Namespaces().Delete(context.Background(), name, metav1.DeleteOptions{})
	})
	return name
}

func podSpec(name string, labels map[string]string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "busybox"}}},
	}
}
