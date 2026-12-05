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
	return strings.Contains(msg, "getting credentials") || strings.Contains(msg, "exec plugin") ||
		strings.Contains(msg, "exec: executable")
}

// IsAuthError reports whether err means the cluster's credentials are no
// longer valid: a 401 from the API server or an exec credential plugin
// failure. A 403 is deliberately not one: Forbidden is RBAC (this identity
// may not do that one thing), not expired credentials, so it must never
// take a whole cluster out of service.
//
// execAuth says the context's user gets credentials from an exec plugin.
// client-go reports a failing plugin as "getting credentials: ..." in token
// mode but, in client-certificate mode (the failure surfaces from the TLS
// GetClientCertificate callback), as "exec: executable X failed ..." or
// another "exec: ..." message. For an exec user every "exec: " error is
// therefore a credential error.
//
// Note: client-go's exec round tripper refreshes credentials once per 401
// before the error reaches Spar, so one plugin run at the moment of expiry
// is unavoidable; what Spar prevents is every run after it.
func IsAuthError(err error, execAuth bool) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return apierrors.IsUnauthorized(err) || isExecCredentialError(msg) ||
		(execAuth && strings.Contains(msg, "exec: "))
}
