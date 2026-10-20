package cluster

import (
	"context"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
)

// probe issues GET /version against the API server, bounded by timeout.
func probe(ctx context.Context, cfg *rest.Config, timeout time.Duration) error {
	c := rest.CopyConfig(cfg)
	c.Timeout = timeout
	dc, err := discovery.NewDiscoveryClientForConfig(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return dc.RESTClient().Get().AbsPath("/version").Do(ctx).Error()
}

// classify maps a connection error to a cluster state and a user-facing
// message. Credential problems (401/403, exec plugin failures) are
// AuthExpired; everything else, including timeouts and dial errors, is
// Unreachable.
func classify(err error) (State, string) {
	if err == nil {
		return Ready, ""
	}
	msg := err.Error()
	if apierrors.IsUnauthorized(err) || apierrors.IsForbidden(err) {
		return AuthExpired, msg
	}
	if isExecCredentialError(msg) {
		return AuthExpired, msg
	}
	// Timeouts, dial and other network errors, and anything unrecognised.
	return Unreachable, msg
}

func isExecCredentialError(msg string) bool {
	return strings.Contains(msg, "getting credentials") || strings.Contains(msg, "exec plugin")
}

// IsAuthError reports whether err means the cluster's credentials are no
// longer valid: a 401 from the API server or an exec credential plugin
// failure. A 403 is deliberately not one: Forbidden is RBAC (this identity
// may not do that one thing), not expired credentials, so it must never
// take a whole cluster out of service.
func IsAuthError(err error) bool {
	if err == nil {
		return false
	}
	return apierrors.IsUnauthorized(err) || isExecCredentialError(err.Error())
}
