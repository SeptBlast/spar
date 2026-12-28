package cache

import (
	"context"
	"strings"
	"sync"
	"time"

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

// ssarTTL is how long an access review's answer is reused. Without it,
// stepping through objects queues behind the client's rate limit.
const ssarTTL = 60 * time.Second

// ssarID identifies one access review. The client stands for the connection:
// a new connection has a new one, so its reviews are asked again.
type ssarID struct {
	kube                             kubernetes.Interface
	group, resource, namespace, verb string
}

type ssarAnswer struct {
	allowed bool
	expires time.Time
}

type ssarCache struct {
	now func() time.Time

	mu      sync.Mutex
	answers map[ssarID]ssarAnswer
}

var reviews = &ssarCache{now: time.Now, answers: map[ssarID]ssarAnswer{}}

func (c *ssarCache) get(id ssarID) (allowed, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.answers[id]
	return a.allowed, ok && c.now().Before(a.expires)
}

// put stores an answer and evicts expired ones, which also releases the
// clients of replaced connections.
func (c *ssarCache) put(id ssarID, allowed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for k, a := range c.answers {
		if !now.Before(a.expires) {
			delete(c.answers, k)
		}
	}
	c.answers[id] = ssarAnswer{allowed: allowed, expires: now.Add(ssarTTL)}
}

func canListWatch(ctx context.Context, kube kubernetes.Interface, gvr resources.GVR, ns string) (bool, error) {
	for _, verb := range []string{"list", "watch"} {
		id := ssarID{kube: kube, group: gvr.Group, resource: gvr.Resource, namespace: ns, verb: verb}
		allowed, ok := reviews.get(id)
		if !ok {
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
			allowed = res.Status.Allowed
			reviews.put(id, allowed)
		}
		if !allowed {
			return false, nil
		}
	}
	return true, nil
}
