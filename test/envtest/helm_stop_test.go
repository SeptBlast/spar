//go:build envtest

package envtest

// Stopping a Helm action against the real Helm client, whose SDK swallows or
// does not record some of the errors a stop produces. A transport hook stops
// the session at an exact request.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/core"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/helm/helmtest"
)

type auditLog struct {
	mu      sync.Mutex
	entries []audit.Entry
}

func (a *auditLog) Record(e audit.Entry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = append(a.entries, e)
	return nil
}

func (a *auditLog) text() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var lines []string
	for _, e := range a.entries {
		lines = append(lines, e.Verb+" "+e.Result+" "+e.Detail)
	}
	return strings.Join(lines, "\n")
}

// request matches a request to stop at.
type request func(method, path string) bool

// stopper stops one session each time the next of at has been sent.
type stopper struct {
	mu   sync.Mutex
	at   []request
	stop func()
	next http.RoundTripper
	// before runs ahead of each request, to inject a racing write.
	before func(*http.Request)
	// fail, when set, answers a request with an error: before it is sent, or
	// with lost after the server has handled it.
	fail func(*http.Request) bool
	lost bool
}

func (s *stopper) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	before, fail, lost := s.before, s.fail, s.lost
	s.mu.Unlock()
	if before != nil {
		before(r)
	}
	failing := fail != nil && fail(r)
	if failing && !lost {
		return nil, errors.New("injected failure")
	}
	res, err := s.next.RoundTrip(r)
	if failing && err == nil {
		_ = res.Body.Close()
		return nil, errors.New("injected: the answer was lost")
	}
	s.mu.Lock()
	var stop func()
	if len(s.at) > 0 && s.at[0](r.Method, r.URL.Path) {
		stop, s.at = s.stop, s.at[1:]
	}
	s.mu.Unlock()
	if stop != nil {
		stop()
	}
	return res, err
}

type stopRig struct {
	*backend
	t     *testing.T
	ns    string
	audit *auditLog
	trips *stopper
}

func newStopRig(t *testing.T) *stopRig {
	t.Helper()
	r := &stopRig{t: t, ns: createNamespace(t, "stop"), audit: &auditLog{}, trips: &stopper{}}
	r.backend = adminBackend(t, backendOpts{audit: r.audit, wrap: func(next http.RoundTripper) http.RoundTripper {
		r.trips.next = next
		return r.trips
	}})
	srv := helmtest.Repo(t, "../testdata/charts/spar-test", "0.1.0")
	require.NoError(t, r.core.HelmAddRepo(context.Background(), core.HelmRepoSpec{Name: "local", URL: srv.URL}))
	return r
}

func (r *stopRig) install(values string) {
	r.t.Helper()
	id, err := r.core.HelmInstall(context.Background(), core.HelmInstallRequest{
		Cluster: r.id, Namespace: r.ns, Release: "app", Chart: "local/spar-test", Values: values,
	})
	sessionDone(r.t, r.ev, id, err)
}

func (r *stopRig) upgrade(values string, rollbackOnFailure bool) (string, error) {
	return r.core.HelmUpgrade(context.Background(), core.HelmUpgradeRequest{
		Cluster: r.id, Namespace: r.ns, Release: "app", Chart: "local/spar-test",
		Values: values, ResetValues: true, RollbackOnFailure: rollbackOnFailure,
	})
}

// stopAt runs start and stops its session at each of the requests in turn.
func (r *stopRig) stopAt(start func() (string, error), at ...request) (failure string) {
	r.t.Helper()
	var id string
	started := make(chan struct{})
	r.trips.mu.Lock()
	r.trips.at = at
	r.trips.stop = func() {
		<-started
		assert.NoError(r.t, r.core.CloseSession(context.Background(), id))
	}
	r.trips.mu.Unlock()
	id, err := start()
	require.NoError(r.t, err)
	close(started)
	failure = r.closed(id)
	r.trips.mu.Lock()
	defer r.trips.mu.Unlock()
	require.Empty(r.t, r.trips.at, "a request to stop at was never sent")
	return failure
}

// sends matches a request by method (POST and server-side apply's PATCH both
// create) and a part of its path.
func sends(part string, methods ...string) request {
	return func(method, path string) bool {
		return slices.Contains(methods, method) && strings.Contains(path, part)
	}
}

// makeReady plays the deployment controller envtest does not run, so that
// waiting for app-web ends.
func (r *stopRig) makeReady() {
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() {
		for ctx.Err() == nil {
			deployments := adminKube.AppsV1().Deployments(r.ns)
			if d, err := deployments.Get(ctx, "app-web", metav1.GetOptions{}); err == nil {
				n := *d.Spec.Replicas
				d.Status = appsv1.DeploymentStatus{
					ObservedGeneration: d.Generation, Replicas: n, ReadyReplicas: n, AvailableReplicas: n, UpdatedReplicas: n,
					Conditions: []appsv1.DeploymentCondition{
						{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionTrue},
						{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionTrue, Reason: "NewReplicaSetAvailable"},
					},
				}
				_, _ = deployments.UpdateStatus(ctx, d, metav1.UpdateOptions{})
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	r.t.Cleanup(func() { cancel(); wg.Wait() })
}

// closed waits for a session and returns its error message.
func (r *stopRig) closed(id string) string {
	r.t.Helper()
	var closed event.Event
	require.Eventually(r.t, func() bool {
		r.ev.mu.Lock()
		defer r.ev.mu.Unlock()
		for _, e := range r.ev.events {
			if e.SessionID == id && e.Type == "session-closed" {
				closed = e
				return true
			}
		}
		return false
	}, time.Minute, 20*time.Millisecond)
	if closed.Error == nil {
		return ""
	}
	return closed.Error.Message
}

// statuses is each revision's status, oldest first.
func (r *stopRig) statuses() []string {
	r.t.Helper()
	history, err := r.core.HelmHistory(context.Background(), r.id, r.ns, "app")
	require.NoError(r.t, err)
	out := make([]string, len(history))
	for i, h := range history {
		out[len(history)-1-i] = h.Status
	}
	return out
}

func (r *stopRig) service() error {
	_, err := adminKube.CoreV1().Services(r.ns).Get(context.Background(), "app-web", metav1.GetOptions{})
	return err
}

func (r *stopRig) secret() error {
	_, err := adminKube.CoreV1().Secrets(r.ns).Get(context.Background(), "app-secret", metav1.GetOptions{})
	return err
}

var deletes = sends("/", http.MethodDelete)

const withExtras = "password: x\nservice: {enabled: true}\n"

// The SDK skips what it cannot read in the delete phase and reports success.
func TestEnvtestHelmStopWhileUpgradeDeletes(t *testing.T) {
	r := newStopRig(t)
	r.install(withExtras)
	r.stopAt(func() (string, error) { return r.upgrade("", false) }, deletes)

	// Revision 2 is revision 1 restored; 3 is the placeholder that guarded the
	// restore and holds the refused release.
	assert.Equal(t, []string{"superseded", "deployed", "failed"}, r.statuses())
	assert.True(t, r.service() == nil || r.secret() == nil, "an object is left")
	assert.Contains(t, r.audit.text(), "helm-upgrade error cancelled")
	assert.NotContains(t, r.audit.text(), "helm-upgrade ok completed")
	// The audit names the revision that holds the refused release.
	assert.Contains(t, r.audit.text(), "helm-upgrade error cancelled chart=spar-test version=0.1.0 revision=3")

	// Revision 1 is still what an upgrade starts from: it removes the rest.
	id, err := r.upgrade("", false)
	sessionDone(t, r.ev, id, err)
	assert.True(t, apierrors.IsNotFound(r.service()), "%v", r.service())
	assert.True(t, apierrors.IsNotFound(r.secret()), "%v", r.secret())
}

func TestEnvtestHelmStopWhileRollbackDeletes(t *testing.T) {
	r := newStopRig(t)
	r.install("")
	id, err := r.upgrade(withExtras, false)
	sessionDone(t, r.ev, id, err)
	r.stopAt(func() (string, error) {
		return r.core.HelmRollback(context.Background(), r.id, r.ns, "app", 1, core.ActionOptions{})
	}, deletes)

	assert.Equal(t, []string{"superseded", "superseded", "deployed", "failed"}, r.statuses())
	assert.Contains(t, r.audit.text(), "helm-rollback error cancelled")
}

// The SDK skips objects whose ownership it cannot read and, with none left to
// delete, purges the history.
func TestEnvtestHelmStopAtUninstallOwnershipCheck(t *testing.T) {
	ctx := context.Background()
	r := newStopRig(t)
	r.install(withExtras)
	// The first object checked: gone already, so nothing is left to delete.
	require.NoError(t, adminKube.CoreV1().Services(r.ns).Delete(ctx, "app-web", metav1.DeleteOptions{}))
	uninstall := func() (string, error) {
		return r.core.HelmUninstall(ctx, r.id, r.ns, "app", core.HelmUninstallOptions{})
	}
	r.stopAt(uninstall, sends("/services/app-web", http.MethodGet))

	assert.Equal(t, []string{"failed"}, r.statuses(), "the release is not forgotten")
	_, err := adminKube.AppsV1().Deployments(r.ns).Get(ctx, "app-web", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Contains(t, r.audit.text(), "helm-uninstall error cancelled")

	id, err := uninstall()
	sessionDone(t, r.ev, id, err)
	_, err = adminKube.AppsV1().Deployments(r.ns).Get(ctx, "app-web", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err), "%v", err)
}

// The SDK creates the rollback's revision and then returns without recording
// a failure to build the objects or run a hook.
func TestEnvtestHelmStopBeforeAndDuringRollbackHook(t *testing.T) {
	for name, at := range map[string]struct {
		values string
		stop   request
	}{
		"after the revision is stored": {stop: sends("/secrets", http.MethodPost)},
		"during the pre-rollback hook": {values: "rollbackHook: true\n", stop: sends("/jobs/", http.MethodPost, http.MethodPatch)},
	} {
		t.Run(name, func(t *testing.T) {
			r := newStopRig(t)
			r.install(at.values)
			id, err := r.upgrade(at.values+"replicas: 2\n", false)
			sessionDone(t, r.ev, id, err)
			r.stopAt(func() (string, error) {
				return r.core.HelmRollback(context.Background(), r.id, r.ns, "app", 1, core.ActionOptions{})
			}, at.stop)

			assert.Equal(t, []string{"superseded", "deployed", "failed"}, r.statuses())
			// Not stuck: "another operation is in progress" otherwise.
			id, err = r.upgrade("replicas: 3", false)
			sessionDone(t, r.ev, id, err)
		})
	}
}

// claim makes another field manager co-own, or take, fields of an object.
func (r *stopRig) claim(patch string, force bool) {
	r.t.Helper()
	_, err := adminKube.CoreV1().ConfigMaps(r.ns).Patch(context.Background(), "app-config", types.ApplyPatchType,
		[]byte(patch), metav1.PatchOptions{FieldManager: "other", Force: &force})
	require.NoError(r.t, err)
}

const claimMessage = `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"app-config"},"data":{"message":"hello"}}`

// A server-side apply conflict is a failure like any other.
func TestEnvtestHelmConflictRollsBack(t *testing.T) {
	r := newStopRig(t)
	r.install("")
	r.claim(claimMessage, false)
	r.makeReady()
	id, err := r.upgrade("message: changed\nreplicas: 2\n", true)
	require.NoError(t, err)
	failure := r.closed(id)

	assert.Contains(t, failure, "conflict")
	assert.Contains(t, failure, "rolled back to revision 1")
	assert.Equal(t, []string{"superseded", "failed", "deployed"}, r.statuses())
	d, err := adminKube.AppsV1().Deployments(r.ns).Get(context.Background(), "app-web", metav1.GetOptions{})
	require.NoError(t, err)
	assert.EqualValues(t, 1, *d.Spec.Replicas)
}

// A second Stop ends the automatic rollback, here waiting for a hook.
func TestEnvtestHelmSecondStopEndsAutomaticRollback(t *testing.T) {
	r := newStopRig(t)
	const values = "rollbackHook: true\n"
	r.install(values)
	// The first Stop ends the upgrade's wait for its pods, the second the
	// rollback that follows.
	failure := r.stopAt(func() (string, error) { return r.upgrade(values+"replicas: 2\n", true) },
		sends("/deployments/app-web", http.MethodPatch),
		sends("/jobs/", http.MethodPost, http.MethodPatch))

	assert.Contains(t, failure, "undoing it was stopped")
	assert.Equal(t, []string{"deployed", "failed", "failed"}, r.statuses())
	assert.Contains(t, r.audit.text(), "helm-rollback error cancelled automatic revision=1")
}

// Helm reads the keep policy from the object in the cluster.
func TestEnvtestHelmPreviewReadsKeepFromTheCluster(t *testing.T) {
	ctx := context.Background()
	r := newStopRig(t)
	annotated := "service: {enabled: true, annotations: {helm.sh/resource-policy: keep}}\n"
	r.install(annotated)
	preview := func() (change string, risks []string) {
		plan, err := r.core.HelmUpgradePreview(ctx, core.HelmUpgradeRequest{
			Cluster: r.id, Namespace: r.ns, Release: "app", Chart: "local/spar-test", ResetValues: true,
		})
		require.NoError(t, err)
		require.Len(t, plan.Changes, 1)
		return plan.Changes[0].Change, plan.Risks
	}
	change, risks := preview()
	assert.Equal(t, "kept", change)
	assert.Empty(t, risks)

	_, err := adminKube.CoreV1().Services(r.ns).Patch(ctx, "app-web", types.JSONPatchType,
		[]byte(`[{"op":"remove","path":"/metadata/annotations/helm.sh~1resource-policy"}]`), metav1.PatchOptions{})
	require.NoError(t, err)
	change, risks = preview()
	assert.Equal(t, "removed", change)
	assert.Len(t, risks, 1, "Helm would delete it")
}
