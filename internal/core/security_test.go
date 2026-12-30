package core

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	metadatafake "k8s.io/client-go/metadata/fake"
	"k8s.io/client-go/rest"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/security"
	"github.com/SeptBlast/spar/internal/stream"
)

// The Security Center never connects on its own, and its targeted reads take
// only the kinds they are for: never a Secret.
func TestSecurityRefusals(t *testing.T) {
	ctx := context.Background()
	f := newFixtureWith(t, false)
	secret := stream.ObjectRef{Cluster: "dev", GVR: secretGVR, Namespace: "default", Name: "s"}
	pod := stream.ObjectRef{Cluster: "dev", GVR: podGVR, Namespace: "default", Name: "p"}
	report := pod
	report.GVR = resources.GVR{Group: "aquasecurity.github.io", Version: "v1alpha1", Resource: "vulnerabilityreports"}

	for _, check := range []string{"privileged", "default-sa-token", "secret-env"} {
		_, err := f.core.SecurityFix(ctx, secret, check)
		assert.Equal(t, apierr.Invalid, codeOf(t, err), check)
	}
	for _, ref := range []stream.ObjectRef{secret, pod, {Cluster: "dev", GVR: resources.GVR{Version: "v1", Resource: "vulnerabilityreports"}}} {
		_, err := f.core.SecurityReport(ctx, ref)
		assert.Equal(t, apierr.Invalid, codeOf(t, err), ref.GVR.Resource)
	}

	_, err := f.core.SecurityPosture(ctx, "dev", SecurityQuery{})
	assert.Equal(t, apierr.Unreachable, codeOf(t, err))
	_, err = f.core.SecurityFix(ctx, pod, "privileged")
	assert.Equal(t, apierr.Unreachable, codeOf(t, err))
	_, err = f.core.SecurityReports(ctx, "dev", "")
	assert.Equal(t, apierr.Unreachable, codeOf(t, err))
	_, err = f.core.SecurityReport(ctx, report)
	assert.Equal(t, apierr.Unreachable, codeOf(t, err))
	_, err = f.core.SecurityPosture(ctx, "nope", SecurityQuery{})
	assert.Equal(t, apierr.NotFound, codeOf(t, err))
	require.Zero(t, f.dials.Load())
}

// Saving a suggested fix with a placeholder left in it would break the object;
// other objects may hold the same text.
func TestPlaceholderRefusal(t *testing.T) {
	f := newFixture(t, configMap("cm1", "default", "5"))
	ref := stream.ObjectRef{Cluster: "dev", GVR: cmGVR, Namespace: "default", Name: "cm1"}
	_, err := f.core.Apply(context.Background(), ref,
		"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm1}\ndata: {s: \"sed s/REPLACE_WITH_VERSION/1.2/\"}\n", "5")
	require.NoError(t, err)

	for _, gvr := range []resources.GVR{security.Deployments, security.CronJobs, security.Pods, security.Roles, security.ClusterRoles} {
		assert.True(t, security.MayHoldPlaceholder(gvr), gvr.Resource)
	}
	assert.False(t, security.MayHoldPlaceholder(cmGVR))
	for _, p := range security.Placeholders {
		assert.Equal(t, p, unfilledPlaceholder(map[string]any{"spec": []any{map[string]any{"image": "web:" + p}}}))
	}
	assert.Empty(t, unfilledPlaceholder(map[string]any{"metadata": map[string]any{"annotations": map[string]any{
		lastAppliedAnnotation: `{"image":"web:REPLACE_WITH_VERSION"}`,
	}}}))
}

// reportServer is an API server that pages vulnerability reports forever and
// fails to list config audit reports.
func reportServer(t *testing.T, pages *atomic.Int64) *cluster.Conn {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "configauditreports") {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","message":"etcd is slow","reason":"InternalError","code":500}`))
			return
		}
		n := pages.Add(1)
		next := "more"
		if n == 30 {
			next = ""
		}
		_, _ = fmt.Fprintf(w, `{"apiVersion":"aquasecurity.github.io/v1alpha1","kind":"VulnerabilityReportList","metadata":{"continue":%q},`+
			`"items":[{"apiVersion":"aquasecurity.github.io/v1alpha1","kind":"VulnerabilityReport","metadata":{"name":"r%d","namespace":"ns"}}]}`, next, n)
	}))
	t.Cleanup(srv.Close)
	dyn, err := dynamic.NewForConfig(&rest.Config{Host: srv.URL, QPS: 1000, Burst: 1000})
	require.NoError(t, err)
	return &cluster.Conn{ID: "dev", Dynamic: dyn}
}

func trivyGVR(resource string) resources.GVR {
	return resources.GVR{Group: security.TrivyGroup, Version: "v1alpha1", Resource: resource}
}

// Reports are large: the pager must not run far ahead of their reading.
func TestReportListingIsBounded(t *testing.T) {
	f := newFixture(t)
	var pages atomic.Int64
	conn := reportServer(t, &pages)
	release := make(chan struct{})
	done := make(chan error)
	var once sync.Once
	go func() {
		done <- f.core.eachListed(context.Background(), "dev", conn, trivyGVR("vulnerabilityreports"), "",
			func(*unstructured.Unstructured) { once.Do(func() { <-release }) })
	}()
	require.Eventually(t, func() bool { return pages.Load() >= 2 }, 5*time.Second, 5*time.Millisecond)
	assert.Never(t, func() bool { return pages.Load() > 3 }, 300*time.Millisecond, 10*time.Millisecond)
	close(release)
	require.NoError(t, <-done)
	assert.EqualValues(t, 30, pages.Load())
}

func TestReportsArePartialWhenATypeFails(t *testing.T) {
	f := newFixture(t)
	var pages atomic.Int64
	got, err := f.core.listReports(context.Background(), "dev", reportServer(t, &pages), map[string]resources.GVR{
		"vulnerabilityreports": trivyGVR("vulnerabilityreports"),
		"configauditreports":   trivyGVR("configauditreports"),
	}, "")
	require.NoError(t, err)
	assert.Len(t, got.Reports, 30)
	require.Len(t, got.Skipped, 1)
	assert.Contains(t, got.Skipped[0], "configauditreports: ")
}

// Naming Deployments reads ReplicaSet metadata, never whole ReplicaSets.
func TestNameDeploymentsReadsMetadataOnly(t *testing.T) {
	f := newFixture(t)
	scheme := metadatafake.NewTestScheme()
	require.NoError(t, metav1.AddMetaToScheme(scheme))
	yes := true
	meta := metadatafake.NewSimpleMetadataClient(scheme, &metav1.PartialObjectMetadata{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSet"},
		ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "ns", OwnerReferences: []metav1.OwnerReference{
			{Kind: "Deployment", Name: "web", Controller: &yes},
		}},
	})
	reports := []TrivyReport{{Ref: stream.ObjectRef{Namespace: "ns"}, WorkloadKind: "ReplicaSet", WorkloadName: "web-1"}}
	// No dynamic client: reading whole objects would panic.
	f.core.nameDeployments(context.Background(), "dev", &cluster.Conn{Metadata: meta}, "", reports)
	assert.Equal(t, "Deployment", reports[0].WorkloadKind)
	assert.Equal(t, "web", reports[0].WorkloadName)
}
