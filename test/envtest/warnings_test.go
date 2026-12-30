//go:build envtest

package envtest

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

func createEvent(t *testing.T, ns, name, typ, reason, pod string, count int32, at time.Time) {
	t.Helper()
	_, err := adminKube.CoreV1().Events(ns).Create(context.Background(), &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		InvolvedObject: corev1.ObjectReference{
			APIVersion: "v1", Kind: "Pod", Namespace: ns, Name: pod, UID: types.UID("uid-" + pod),
		},
		Type: typ, Reason: reason, Message: reason + " happened", Count: count,
		Source: corev1.EventSource{Component: "kubelet"}, LastTimestamp: metav1.NewTime(at), FirstTimestamp: metav1.NewTime(at),
	}, metav1.CreateOptions{})
	require.NoError(t, err)
}

// Warning events are summed per involved object; Normal and old ones are left
// out, and later events arrive through the informer.
func TestEnvtestWarnings(t *testing.T) {
	ctx := context.Background()
	ns := createNamespace(t, "warnings")
	b := adminBackend(t, backendOpts{})
	now := time.Now()
	createEvent(t, ns, "a1", corev1.EventTypeWarning, "BackOff", "a", 3, now.Add(-10*time.Minute))
	createEvent(t, ns, "a2", corev1.EventTypeWarning, "Unhealthy", "a", 0, now.Add(-time.Minute))
	createEvent(t, ns, "b1", corev1.EventTypeWarning, "FailedMount", "b", 1, now.Add(-5*time.Minute))
	createEvent(t, ns, "n", corev1.EventTypeNormal, "Pulled", "c", 1, now)
	createEvent(t, ns, "old", corev1.EventTypeWarning, "BackOff", "d", 1, now.Add(-2*time.Hour))

	sum, err := b.core.Warnings(ctx, b.id, []string{ns})
	require.NoError(t, err)
	assert.Equal(t, 5, sum.Total)
	require.Len(t, sum.Objects, 2)
	a := sum.Objects[0]
	assert.Equal(t, []any{"Pod", "v1", ns, "a", "uid-a", "Unhealthy", "Unhealthy happened", 4},
		[]any{a.Kind, a.APIVersion, a.Namespace, a.Name, a.UID, a.Reason, a.Message, a.Count})
	assert.Equal(t, "b", sum.Objects[1].Name)

	createEvent(t, ns, "c1", corev1.EventTypeWarning, "Failed", "c", 1, now)
	require.Eventually(t, func() bool {
		sum, err := b.core.Warnings(ctx, b.id, []string{ns})
		return err == nil && len(sum.Objects) == 3 && sum.Objects[0].Name == "c"
	}, 30*time.Second, 50*time.Millisecond)

	all, err := b.core.Warnings(ctx, b.id, nil)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, all.Total, 6)
}

// userBackend connects as a user who may do with events only what each
// namespace's rules say.
func userBackend(t *testing.T, name string, rules map[string][]string, o backendOpts) *backend {
	t.Helper()
	ctx := context.Background()
	for ns, verbs := range rules {
		_, err := adminKube.RbacV1().Roles(ns).Create(ctx, &rbacv1.Role{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Rules:      []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"events"}, Verbs: verbs}},
		}, metav1.CreateOptions{})
		require.NoError(t, err)
		_, err = adminKube.RbacV1().RoleBindings(ns).Create(ctx, &rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: name},
			Subjects:   []rbacv1.Subject{{APIGroup: "rbac.authorization.k8s.io", Kind: "User", Name: name}},
		}, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	user, err := testEnv.AddUser(envtest.User{Name: name}, nil)
	require.NoError(t, err)
	raw, err := user.KubeConfig()
	require.NoError(t, err)
	kc, err := clientcmd.Load(raw)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "user.kubeconfig")
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	return newBackend(t, path, kc.CurrentContext, o)
}

// A denied namespace is skipped, not fatal; one with list but no watch counts
// as denied; and no informer starts for either.
func TestEnvtestWarningsScopes(t *testing.T) {
	ctx := context.Background()
	allowed, listOnly, denied := createNamespace(t, "ev-ok"), createNamespace(t, "ev-list"), createNamespace(t, "ev-no")
	for _, ns := range []string{allowed, listOnly, denied} {
		createEvent(t, ns, "e", corev1.EventTypeWarning, "BackOff", "a", 1, time.Now())
	}
	b := userBackend(t, "some-events-user-"+allowed, map[string][]string{
		allowed: {"list", "watch"}, listOnly: {"list"},
	}, backendOpts{})

	sum, err := b.core.Warnings(ctx, b.id, []string{allowed, listOnly, denied})
	require.NoError(t, err)
	require.Len(t, sum.Objects, 1)
	assert.Equal(t, allowed, sum.Objects[0].Namespace)
	info, err := b.core.Debug(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, info.ActiveInformers)

	for _, namespaces := range [][]string{{denied}, nil} {
		_, err = b.core.Warnings(ctx, b.id, namespaces)
		var ae *apierr.Error
		require.ErrorAs(t, err, &ae, "%v", namespaces)
		assert.Equal(t, apierr.Forbidden, ae.Code)
	}
}

// With cluster-wide access the Events table's informer serves any namespace
// selection, and it outlives a grace shorter than the poll interval.
func TestEnvtestWarningsShareOneInformer(t *testing.T) {
	ctx := context.Background()
	one, two, other := createNamespace(t, "ev-one"), createNamespace(t, "ev-two"), createNamespace(t, "ev-other")
	for _, ns := range []string{one, two, other} {
		createEvent(t, ns, "e", corev1.EventTypeWarning, "BackOff", "a", 1, time.Now())
	}
	b := adminBackend(t, backendOpts{grace: 10 * time.Millisecond})
	_, err := b.core.Subscribe(ctx, stream.Query{Clusters: []string{b.id}, GVR: resources.GVR{Version: "v1", Resource: "events"}})
	require.NoError(t, err)
	// The table's events informer and the CRD watch of its type discovery.
	table, err := b.core.Debug(ctx)
	require.NoError(t, err)

	sum, err := b.core.Warnings(ctx, b.id, []string{one, two})
	require.NoError(t, err)
	assert.Equal(t, 2, sum.Total)
	info, err := b.core.Debug(ctx)
	require.NoError(t, err)
	assert.Equal(t, table.ActiveInformers, info.ActiveInformers)

	alone := adminBackend(t, backendOpts{grace: 10 * time.Millisecond})
	_, err = alone.core.Warnings(ctx, alone.id, []string{one})
	require.NoError(t, err)
	time.Sleep(200 * time.Millisecond)
	info, err = alone.core.Debug(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, info.ActiveInformers, "kept for the next poll")
}

// holdEvents holds the events LIST back until released.
type holdEvents struct {
	release chan struct{}
	next    http.RoundTripper
}

func (h holdEvents) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/events") {
		select {
		case <-h.release:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return h.next.RoundTrip(r)
}

// A first sync that takes longer than one call is not a failure: the summary
// says it is loading, and a later call has the events.
func TestEnvtestWarningsStillSyncing(t *testing.T) {
	ns := createNamespace(t, "ev-slow")
	createEvent(t, ns, "e", corev1.EventTypeWarning, "BackOff", "a", 1, time.Now())
	release := make(chan struct{})
	b := adminBackend(t, backendOpts{wrap: func(next http.RoundTripper) http.RoundTripper { return holdEvents{release, next} }})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	sum, err := b.core.Warnings(ctx, b.id, []string{ns})
	require.NoError(t, err)
	assert.True(t, sum.Syncing)
	assert.Empty(t, sum.Objects)

	close(release)
	require.Eventually(t, func() bool {
		sum, err = b.core.Warnings(context.Background(), b.id, []string{ns})
		return err == nil && !sum.Syncing && len(sum.Objects) == 1
	}, 30*time.Second, 50*time.Millisecond)
}
