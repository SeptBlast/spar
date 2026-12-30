package core

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/SeptBlast/spar/internal/apierr"
)

func TestSyncPatchRefusals(t *testing.T) {
	for _, tt := range []struct {
		name, manifest string
		opts           ArgoSyncOptions
		code           apierr.Code
		message        string
	}{
		{
			name:     "deleting",
			manifest: `metadata: {deletionTimestamp: "2026-01-02T03:04:05Z"}`,
			code:     apierr.Conflict, message: argoDeletingMessage,
		},
		{
			name:     "requested operation",
			manifest: `operation: {sync: {}}`,
			code:     apierr.Conflict, message: argoBusyMessage,
		},
		{
			name:     "a phase left behind by a removed operation",
			manifest: `status: {operationState: {phase: Running}}`,
		},
		{
			name:     "revision with several sources",
			manifest: `spec: {sources: [{repoURL: a}]}`,
			opts:     ArgoSyncOptions{Revision: "v2"},
			code:     apierr.Invalid, message: argoMultiSrcMessage,
		},
		{
			name:     "another revision while auto-syncing",
			manifest: `spec: {source: {targetRevision: main}, syncPolicy: {automated: {}}}`,
			opts:     ArgoSyncOptions{Revision: "v2"},
			code:     apierr.Invalid, message: argoAutoSyncMessage,
		},
		{
			name:     "the target revision while auto-syncing",
			manifest: `spec: {source: {targetRevision: main}, syncPolicy: {automated: {}}}`,
			opts:     ArgoSyncOptions{Revision: "main"},
		},
		{
			name:     "a dry run of another revision while auto-syncing",
			manifest: `spec: {syncPolicy: {automated: {}}}`,
			opts:     ArgoSyncOptions{Revision: "v2", DryRun: true},
		},
		{
			name:     "auto-sync disabled",
			manifest: `spec: {syncPolicy: {automated: {enabled: false}}}`,
			opts:     ArgoSyncOptions{Revision: "v2"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			u := &unstructured.Unstructured{}
			require.NoError(t, yaml.Unmarshal([]byte(tt.manifest), &u.Object))
			_, err := syncPatch(u, tt.opts, "me")
			if tt.code == "" {
				require.NoError(t, err)
				return
			}
			require.Equal(t, tt.code, codeOf(t, err))
			assert.Equal(t, tt.message, msgOf(t, err))
		})
	}
}

// The fixed messages reach the audit log; API server text does not.
func TestGitOpsAuditMessages(t *testing.T) {
	for _, msg := range []string{argoAutoSyncMessage, argoMultiSrcMessage, fluxSuspendedMessage, fluxResetMessage} {
		assert.Equal(t, "invalid: "+msg, auditError(apierr.New(apierr.Invalid, "%s", msg)))
	}
}

func TestGitOpsNeedsAConnectedCluster(t *testing.T) {
	f := newFixtureWith(t, false)
	ctx := context.Background()
	ref := objRef("dev", "argoproj.io", "applications", "default", "web")
	for name, err := range map[string]error{
		"sync":      f.core.ArgoSync(ctx, ref, ArgoSyncOptions{}),
		"refresh":   f.core.ArgoRefresh(ctx, ref, false),
		"reconcile": f.core.FluxReconcile(ctx, ref, false),
		"suspend":   f.core.FluxSuspend(ctx, ref, true),
		"drift":     errOf(f.core.GitOpsDrift(ctx, "dev")),
	} {
		assert.Equal(t, apierr.Unreachable, codeOf(t, err), name)
	}
	assert.Zero(t, f.dials.Load(), "no call dials")
}

func errOf[T any](_ T, err error) error { return err }
