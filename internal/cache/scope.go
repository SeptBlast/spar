package cache

import (
	"context"
	"strings"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/resources"
	authv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Scopes decides which informer scopes serve a list of gvr. A single
// element "" means one cluster-wide informer; otherwise each element is a
// namespace to run its own informer in. Access is probed with
// SelfSubjectAccessReview for both list and watch.
func Scopes(ctx context.Context, kube kubernetes.Interface, gvr resources.GVR, namespaced bool, namespaces []string) ([]string, error) {
	if !namespaced {
		return []string{""}, nil
	}
	ok, err := canListWatch(ctx, kube, gvr, "")
	if err != nil {
		return nil, err
	}
	if ok {
		return []string{""}, nil
	}
	if len(namespaces) == 0 {
		return nil, apierr.New(apierr.Forbidden, "no cluster-wide access to %s; select a namespace", gvr.Resource)
	}
	seen := make(map[string]bool, len(namespaces))
	var allowed []string
	for _, ns := range namespaces {
		if seen[ns] {
			continue
		}
		seen[ns] = true
		ok, err := canListWatch(ctx, kube, gvr, ns)
		if err != nil {
			return nil, err
		}
		if ok {
			allowed = append(allowed, ns)
		}
	}
	if len(allowed) == 0 {
		return nil, apierr.New(apierr.Forbidden, "no access to %s in namespaces %s", gvr.Resource, strings.Join(namespaces, ","))
	}
	return allowed, nil
}

func canListWatch(ctx context.Context, kube kubernetes.Interface, gvr resources.GVR, ns string) (bool, error) {
	for _, verb := range []string{"list", "watch"} {
		review := &authv1.SelfSubjectAccessReview{
			Spec: authv1.SelfSubjectAccessReviewSpec{
				ResourceAttributes: &authv1.ResourceAttributes{
					Verb:      verb,
					Group:     gvr.Group,
					Resource:  gvr.Resource,
					Namespace: ns,
				},
			},
		}
		res, err := kube.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, review, metav1.CreateOptions{})
		if err != nil {
			return false, apierr.FromK8s(err)
		}
		if !res.Status.Allowed {
			return false, nil
		}
	}
	return true, nil
}
