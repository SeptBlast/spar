package helm

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v4/pkg/action"
	chartcommon "helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// Hooks and crds/ are not in the manifest; the plan names them.
func TestPreviewListsHooksAndCRDs(t *testing.T) {
	cfg := action.NewConfiguration()
	cfg.Releases = storage.Init(driver.NewMemory())
	cfg.KubeClient = &kubefake.PrintingKubeClient{Out: io.Discard, LogOutput: io.Discard}
	cfg.Capabilities = chartcommon.DefaultCapabilities.Copy()
	c := &chart.Chart{
		Metadata: &chart.Metadata{APIVersion: chart.APIVersionV2, Name: "c", Version: "1.0.0"},
		Files: []*chartcommon.File{{Name: "crds/widgets.yaml", Data: []byte(
			"apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata:\n  name: widgets.example.com\n")}},
		Templates: []*chartcommon.File{{Name: "templates/job.yaml", Data: []byte(
			"apiVersion: batch/v1\nkind: Job\nmetadata:\n  name: migrate\n  annotations:\n    helm.sh/hook: pre-install,pre-upgrade\n")}},
	}
	p, err := PreviewInstall(context.Background(), cfg, c, InstallRequest{Namespace: "team", Release: "app"})
	require.NoError(t, err)
	assert.Equal(t, []Hook{{Kind: "Job", Name: "migrate", Events: []string{"pre-install", "pre-upgrade"}}}, p.Hooks)
	assert.Equal(t, []string{"widgets.example.com"}, p.CRDs)
}

// A cancelled action must not reach the cluster, while its release storage,
// which uses the connection's own client, still can.
func TestConfigurationRefusesRequestsOnceGated(t *testing.T) {
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/version" {
			_, _ = io.WriteString(w, `{"gitVersion":"v1.37.0"}`)
			return
		}
		_, _ = io.WriteString(w, `{"kind":"SecretList","apiVersion":"v1","items":[]}`)
	}))
	t.Cleanup(srv.Close)
	restCfg := &rest.Config{Host: srv.URL}
	var closed error
	gate := NewGate(func() error { return closed })
	cfg, err := NewConfiguration(restCfg, kubernetes.NewForConfigOrDie(restCfg), "team", gate)
	require.NoError(t, err)
	require.NoError(t, cfg.KubeClient.IsReachable())
	assert.Equal(t, []string{"/version"}, requests)

	closed = context.Canceled
	assert.ErrorContains(t, cfg.KubeClient.IsReachable(), "context canceled")
	assert.Len(t, requests, 1)
	assert.True(t, gate.Refused())
	_, err = cfg.Releases.ListReleases()
	require.NoError(t, err)
	assert.Len(t, requests, 2)
}

// An OCI tag may differ from the chart's version; the apply requests the tag.
func TestOCITag(t *testing.T) {
	for path, want := range map[string]string{
		"/charts/app:v1.2.3":                "v1.2.3",
		"charts/app:1.2.3":                  "1.2.3",
		"/charts/app@sha256:0123456789abcd": "",
		"/charts/app":                       "",
	} {
		assert.Equal(t, want, ociTag(&url.URL{Scheme: "oci", Host: "registry.example:5000", Path: path}), path)
	}
}

// The CLI copies labels to the revisions it creates, so a label alone does
// not make a later revision the action's.
func TestAbandonMarksOnlyItsOwnRevision(t *testing.T) {
	cfg := action.NewConfiguration()
	cfg.Releases = storage.Init(driver.NewMemory())
	store := func(n int, status rcommon.Status, labels map[string]string) {
		require.NoError(t, cfg.Releases.Create(&release.Release{
			Name: "app", Version: n, Labels: labels,
			Info: &release.Info{Status: status},
		}))
	}
	store(1, rcommon.StatusSuperseded, nil)
	before, err := Before(cfg, "app")
	require.NoError(t, err)
	ours := map[string]string{actionLabel: "abc"}
	store(2, rcommon.StatusSuperseded, ours)
	store(3, rcommon.StatusDeployed, ours) // a CLI upgrade of ours

	_, err = Abandon(cfg, "app", before, Own{Action: "abc"}, true, "stopped")
	require.NoError(t, err)
	history, err := History(cfg, "app")
	require.NoError(t, err)
	assert.Equal(t, "deployed", history[0].Status)
}

// A typed list's items may leave out their kind: a Secret is still masked.
func TestPreviewMasksSecretListItems(t *testing.T) {
	cfg := action.NewConfiguration()
	cfg.Releases = storage.Init(driver.NewMemory())
	cfg.KubeClient = &kubefake.PrintingKubeClient{Out: io.Discard, LogOutput: io.Discard}
	cfg.Capabilities = chartcommon.DefaultCapabilities.Copy()
	c := &chart.Chart{
		Metadata: &chart.Metadata{APIVersion: chart.APIVersionV2, Name: "c", Version: "1.0.0"},
		Templates: []*chartcommon.File{{Name: "templates/list.yaml", Data: []byte(
			"apiVersion: v1\nkind: SecretList\nitems:\n- metadata: {name: listed}\n  stringData: {token: hunter2}\n")}},
	}
	p, err := PreviewInstall(context.Background(), cfg, c, InstallRequest{Namespace: "team", Release: "app"})
	require.NoError(t, err)
	assert.Contains(t, p.New, "token: '***'")
	assert.NotContains(t, p.New, "hunter2")
	require.Len(t, p.Changes, 1)
	assert.Equal(t, "Secret", p.Changes[0].Kind)
	assert.NotContains(t, p.Changes[0].New, "hunter2")
}
