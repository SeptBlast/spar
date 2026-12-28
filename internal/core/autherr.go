package core

import (
	"errors"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
)

// apiError converts the failure of a direct call on conn, cluster id's
// connection, into an *apierr.Error. A rejected credential also moves the
// cluster to auth_expired, as an informer failure does: the UI stops polling
// and nothing re-runs a credential plugin until the user reconnects.
func (c *Core) apiError(id string, conn *cluster.Conn, err error) *apierr.Error {
	if !authFailure(err, conn.ExecAuth) {
		return apierr.FromK8s(err)
	}
	msg := err.Error()
	var ae *apierr.Error
	if errors.As(err, &ae) {
		msg = ae.Message
	}
	c.clusters.MarkAuthExpired(id, conn, msg)
	return apierr.New(apierr.AuthExpired, "%s", msg)
}

// authFailure is cluster.IsAuthError, except that an answer from the API
// server counts only as a 401: its text (an admission webhook's, a container
// runtime's) may mention "exec: " without any credential being wrong.
func authFailure(err error, execAuth bool) bool {
	var ae *apierr.Error
	if errors.As(err, &ae) {
		switch ae.Code {
		case apierr.AuthExpired:
			return true
		case apierr.Unreachable, apierr.Internal:
			return cluster.IsAuthError(err, execAuth)
		}
		return false
	}
	var status apierrors.APIStatus
	if errors.As(err, &status) {
		return apierrors.IsUnauthorized(err)
	}
	return cluster.IsAuthError(err, execAuth)
}
