package helm

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"sync/atomic"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/kube"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/kubernetes"
	corev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/SeptBlast/spar/internal/apierr"
)

// The field manager of server-side apply, as the Helm CLI sets it: left
// unset, the SDK uses the binary's name, and releases made by one of Spar and
// the CLI conflict with every change by the other. Set once, before any use.
func init() { kube.ManagedFieldsManager = "helm" }

// quiet drops the SDK's logs: at debug level they hold manifests and values.
var quiet = slog.DiscardHandler

// NewConfiguration is Helm's action configuration over a cluster connection
// Spar already has: restCfg (so exec plugins, proxies and TLS behave as
// everywhere else, and no kubeconfig is read again) and kube, whose Secrets
// hold the releases. namespace scopes release storage; "" means all, for
// listing only. It contacts nothing.
//
// Every request Helm itself makes is refused once gate is closed, so an
// action that was cancelled stops part-way. Release storage goes through
// client: it can still record the outcome, but no longer delete history.
func NewConfiguration(restCfg *rest.Config, client kubernetes.Interface, namespace string, gate *Gate) (*action.Configuration, error) {
	if restCfg == nil {
		return nil, apierr.New(apierr.Internal, "cluster has no REST config")
	}
	gated := rest.CopyConfig(restCfg)
	gated.Wrap(func(next http.RoundTripper) http.RoundTripper { return gatedTransport{gate: gate, next: next} })
	getter := &restGetter{config: gated, namespace: namespace}
	kc := kube.New(getter)
	kc.Namespace = namespace
	kc.SetLogger(quiet)
	secrets := driver.NewSecrets(gatedSecrets{SecretInterface: client.CoreV1().Secrets(namespace), gate: gate})
	secrets.SetLogger(quiet)
	store := storage.Init(secrets)
	store.SetLogger(quiet)

	cfg := action.NewConfiguration(action.ConfigurationSetLogger(quiet))
	cfg.RESTClientGetter = getter
	cfg.KubeClient = kc
	cfg.Releases = store
	cfg.HookOutputFunc = func(_, _, _ string) io.Writer { return io.Discard }
	return cfg, nil
}

// Gate shuts Helm out of the cluster once its check fails, and remembers that
// it did: the SDK ignores some of the errors, and reports success.
type Gate struct {
	check   func() error
	refused atomic.Bool
}

// NewGate is a Gate that is open while check returns nil.
func NewGate(check func() error) *Gate { return &Gate{check: check} }

// Err is why the gate is closed, or nil.
func (g *Gate) Err() error { return g.check() }

// Refused reports whether a request was refused.
func (g *Gate) Refused() bool { return g.refused.Load() }

func (g *Gate) pass() error {
	err := g.check()
	if err != nil {
		g.refused.Store(true)
	}
	return err
}

// gatedSecrets refuses deletes through a closed gate: an action that was
// stopped must not forget a release whose objects may remain.
type gatedSecrets struct {
	corev1.SecretInterface
	gate *Gate
}

func (s gatedSecrets) Delete(ctx context.Context, name string, opts metav1.DeleteOptions) error {
	if err := s.gate.pass(); err != nil {
		return err
	}
	return s.SecretInterface.Delete(ctx, name, opts)
}

type gatedTransport struct {
	gate *Gate
	next http.RoundTripper
}

func (t gatedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.gate.pass(); err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	return t.next.RoundTrip(req)
}

// restGetter is a genericclioptions.RESTClientGetter over a *rest.Config.
type restGetter struct {
	config    *rest.Config
	namespace string
}

func (g *restGetter) ToRESTConfig() (*rest.Config, error) { return rest.CopyConfig(g.config), nil }

func (g *restGetter) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) {
	d, err := discovery.NewDiscoveryClientForConfig(rest.CopyConfig(g.config))
	if err != nil {
		return nil, err
	}
	return memory.NewMemCacheClient(d), nil
}

func (g *restGetter) ToRESTMapper() (meta.RESTMapper, error) {
	d, err := g.ToDiscoveryClient()
	if err != nil {
		return nil, err
	}
	mapper := restmapper.NewDeferredDiscoveryRESTMapper(d)
	return restmapper.NewShortcutExpander(mapper, d, nil), nil
}

// ToRawKubeConfigLoader only answers the namespace: the connection comes from
// ToRESTConfig.
func (g *restGetter) ToRawKubeConfigLoader() clientcmd.ClientConfig { return rawLoader{g} }

type rawLoader struct{ g *restGetter }

func (l rawLoader) RawConfig() (clientcmdapi.Config, error) { return clientcmdapi.Config{}, nil }
func (l rawLoader) ClientConfig() (*rest.Config, error)     { return l.g.ToRESTConfig() }
func (l rawLoader) Namespace() (string, bool, error)        { return l.g.namespace, true, nil }
func (l rawLoader) ConfigAccess() clientcmd.ConfigAccess    { return clientcmd.NewDefaultPathOptions() }
