package cluster

import (
	"errors"
	"fmt"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// The strings are the ones client-go v0.37.1 produces (plugin/pkg/client/
// auth/exec/exec.go): "getting credentials: ..." in token mode, and the
// plain "exec: ..." errors that surface through TLS GetClientCertificate in
// client-certificate mode.
func TestIsAuthError(t *testing.T) {
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "", errors.New("rbac"))
	tests := []struct {
		name     string
		err      error
		execAuth bool
		want     bool
	}{
		{"nil", nil, true, false},
		{"401", apierrors.NewUnauthorized("expired"), false, true},
		{"wrapped 401", fmt.Errorf("failed to list: %w", apierrors.NewUnauthorized("x")), false, true},
		{"403 is RBAC", forbidden, true, false},
		{"token mode", errors.New(`Get "https://x/api": getting credentials: exec: executable aws failed with exit code 255`), true, true},
		{"cert mode exit code", errors.New(`Get "https://x/api": tls: failed to run exec: executable gke-gcloud-auth-plugin failed with exit code 1`), false, true},
		{"cert mode other exec error", errors.New(`tls: exec: fork/exec /bin/aws: no such file or directory`), true, true},
		{"exec: needs ExecAuth", errors.New(`exec: something odd`), false, false},
		{"network", errors.New("dial tcp 10.0.0.1:443: connect: connection refused"), true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsAuthError(tc.err, tc.execAuth); got != tc.want {
				t.Fatalf("IsAuthError = %v, want %v", got, tc.want)
			}
		})
	}
}
