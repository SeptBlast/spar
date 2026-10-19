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
	if strings.Contains(msg, "getting credentials") || strings.Contains(msg, "exec plugin") {
		return AuthExpired, msg
	}
	// Timeouts, dial and other network errors, and anything unrecognised.
	return Unreachable, msg
}
