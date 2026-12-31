package metrics

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/SeptBlast/spar/internal/config"
)

// detectionRules are tried in order; the first that matches any Service
// decides. ports are the port names preferred, best first.
var detectionRules = []struct {
	selector string
	ports    []string
}{
	{"operated-prometheus=true", []string{"web"}},
	{"app.kubernetes.io/name=prometheus", []string{"web", "http-web", "http", "https"}},
	{"app=prometheus,component=server", []string{"web", "http-web", "http", "https"}},
}

// Detect lists the Services that look like a Prometheus, as service-mode
// sources sorted by namespace and name. A user refused the cluster-wide list
// is asked for in scopes instead; when every one is refused the refusal is
// returned. searched names the namespaces listed in that case, and is nil when
// the whole cluster was.
func Detect(ctx context.Context, kube kubernetes.Interface, scopes []string) (found []config.MetricsSource, searched []string, err error) {
	namespaces := []string{metav1.NamespaceAll}
	for _, rule := range detectionRules {
		services, err := listServices(ctx, kube, rule.selector, namespaces)
		if apierrors.IsForbidden(err) && namespaces[0] == metav1.NamespaceAll && len(scopes) > 0 {
			namespaces, searched = scopes, scopes
			services, err = listServices(ctx, kube, rule.selector, namespaces)
		}
		if err != nil {
			return nil, nil, err
		}
		var out []config.MetricsSource
		for i := range services {
			if src, ok := serviceSourceOf(&services[i], rule.ports); ok {
				out = append(out, src)
			}
		}
		if len(out) > 0 {
			slices.SortFunc(out, func(a, b config.MetricsSource) int {
				return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Service, b.Service))
			})
			return out, searched, nil
		}
	}
	return nil, searched, nil
}

// listServices lists selector in namespaces. A refused namespace is skipped
// unless all are.
func listServices(ctx context.Context, kube kubernetes.Interface, selector string, namespaces []string) ([]corev1.Service, error) {
	var out []corev1.Service
	var refused error
	read := 0
	for _, ns := range namespaces {
		list, err := kube.CoreV1().Services(ns).List(ctx, metav1.ListOptions{LabelSelector: selector})
		switch {
		case apierrors.IsForbidden(err):
			refused = err
		case err != nil:
			return nil, err
		default:
			read++
			out = append(out, list.Items...)
		}
	}
	if read == 0 {
		return nil, refused
	}
	return out, nil
}

// serviceSourceOf picks s's query port: a preferred name, else 9090, else the
// first. A Service without ports cannot be used.
func serviceSourceOf(s *corev1.Service, names []string) (config.MetricsSource, bool) {
	if len(s.Spec.Ports) == 0 {
		return config.MetricsSource{}, false
	}
	i := -1
	for _, name := range names {
		if i = slices.IndexFunc(s.Spec.Ports, func(p corev1.ServicePort) bool { return p.Name == name }); i >= 0 {
			break
		}
	}
	if i < 0 {
		i = max(0, slices.IndexFunc(s.Spec.Ports, func(p corev1.ServicePort) bool { return p.Port == 9090 }))
	}
	p := s.Spec.Ports[i]
	src := config.MetricsSource{Mode: ModeService, Namespace: s.Namespace, Service: s.Name, Port: cmp.Or(p.Name, strconv.Itoa(int(p.Port)))}
	if strings.Contains(p.Name, "https") {
		src.Scheme = "https"
	}
	return src, true
}
