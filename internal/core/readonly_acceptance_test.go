package core

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/forward"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

// nonMutatingAPI lists the API methods that never change cluster state: reads,
// subscriptions, local settings and kubeconfig edits, and operations on
// already open sessions (a read-only cluster has no shell session or
// port-forward: opening one is refused and tagging a cluster read-only closes
// them), and removing a saved forward.
var nonMutatingAPI = []string{
	"ListClusters", "ConnectCluster", "DisconnectCluster", "SetClusterTags",
	"GetHotbar", "SetHotbar", "ListResourceTypes",
	"Subscribe", "SubscribeObject", "Unsubscribe", "Get", "Events",
	"OpenLogs", "OpenMultiLogs", "FrontendReady", "SessionInput", "SessionResize", "CloseSession",
	"NodeResources", "PodResources", "ClusterSummary", "StorageSummary", "CostSummary", "PodMetrics", "NodeMetrics", "ContainerMetrics", "Debug",
	// Metrics sources: reads, and a Keychain item of this machine.
	"MetricsSource", "TestMetricsSource", "SetMetricsSecret", "QueryMetrics", "GPUMetrics",
	"GetSettings", "SaveSettings", "ListKubeconfigFiles", "ReadKubeconfig",
	"WriteKubeconfig", "RenameContext", "DeleteContext", "SetContextNamespace",
	"RolloutHistory", "DrainPreview",
	"StopPortForward", "ListPortForwards", "ListSavedForwards", "DeleteSavedForward",
	// Helm reads and previews, and the local chart repositories.
	"HelmReleases", "HelmRelease", "HelmHistory", "HelmDiffRevisions", "HelmUpgradePreview", "HelmInstallPreview",
	"HelmRepos", "HelmAddRepo", "HelmRemoveRepo", "HelmUpdateRepos", "HelmSearchCharts", "HelmChartInfo",
	"ValidateYAML", "Warnings", "GitOpsDrift",
	// The Security Center only reads.
	"SecurityPosture", "SecurityFix", "SecurityReports", "SecurityReport",
	// AI providers: a Keychain item of this machine, and one request to the provider.
	"SetAIKey", "TestAIProvider", "PreviewAI", "StartAI", "CancelAIPreview",
	// Cloud discovery reads the user's cloud accounts and writes Spar's own kubeconfigs.
	"CloudScopes", "CloudDiscover", "CloudAdd", "CloudCancel",
}

// Spec §11.1 criterion 6: a read-only cluster refuses every mutation, nothing
// reaches the API server, and the refused attempt is audited.
func TestReadOnlyClusterRefusesEveryMutation(t *testing.T) {
	ref := stream.ObjectRef{Cluster: "ro", GVR: cmGVR, Namespace: "default", Name: "cm1"}
	at := func(group, resource string) stream.ObjectRef {
		return stream.ObjectRef{
			Cluster: "ro", GVR: resources.GVR{Group: group, Version: "v1", Resource: resource},
			Namespace: "default", Name: "x",
		}
	}
	deploy, cron, node := at("apps", "deployments"), at("batch", "cronjobs"), at("", "nodes")
	node.Namespace = ""
	mutating := map[string]struct {
		verb string
		call func(context.Context, API) error
	}{
		"Apply": {verb: "apply", call: func(ctx context.Context, api API) error {
			_, err := api.Apply(ctx, ref, cmYAML, "5")
			return err
		}},
		"ArgoSync": {verb: "argocd-sync", call: func(ctx context.Context, api API) error {
			return api.ArgoSync(ctx, at("argoproj.io", "applications"), ArgoSyncOptions{})
		}},
		"ArgoRefresh": {verb: "argocd-refresh", call: func(ctx context.Context, api API) error {
			return api.ArgoRefresh(ctx, at("argoproj.io", "applications"), false)
		}},
		"FluxReconcile": {verb: "flux-reconcile", call: func(ctx context.Context, api API) error {
			return api.FluxReconcile(ctx, at("kustomize.toolkit.fluxcd.io", "kustomizations"), false)
		}},
		"FluxSuspend": {verb: "flux-suspend", call: func(ctx context.Context, api API) error {
			return api.FluxSuspend(ctx, at("kustomize.toolkit.fluxcd.io", "kustomizations"), true)
		}},
		"HelmInstall": {verb: "helm-install", call: func(ctx context.Context, api API) error {
			_, err := api.HelmInstall(ctx, HelmInstallRequest{Cluster: "ro", Namespace: "default", Release: "x", Chart: "r/c"})
			return err
		}},
		"HelmUpgrade": {verb: "helm-upgrade", call: func(ctx context.Context, api API) error {
			_, err := api.HelmUpgrade(ctx, HelmUpgradeRequest{Cluster: "ro", Namespace: "default", Release: "x", Chart: "r/c"})
			return err
		}},
		"HelmRollback": {verb: "helm-rollback", call: func(ctx context.Context, api API) error {
			_, err := api.HelmRollback(ctx, "ro", "default", "x", 1, ActionOptions{})
			return err
		}},
		"HelmUninstall": {verb: "helm-uninstall", call: func(ctx context.Context, api API) error {
			_, err := api.HelmUninstall(ctx, "ro", "default", "x", HelmUninstallOptions{})
			return err
		}},
		"SetDataKey": {verb: "apply", call: func(ctx context.Context, api API) error {
			_, err := api.SetDataKey(ctx, ref, "k", "changed", "5")
			return err
		}},
		"Delete": {verb: "delete", call: func(ctx context.Context, api API) error {
			return api.Delete(ctx, ref, DeleteOptions{Confirm: ref.Name})
		}},
		"DeleteMany": {verb: "delete", call: func(ctx context.Context, api API) error {
			res, err := api.DeleteMany(ctx, []stream.ObjectRef{ref}, DeleteOptions{Confirm: "delete 1"})
			if err != nil || len(res) != 1 || res[0].Error == nil {
				return err
			}
			return res[0].Error
		}},
		"Scale": {verb: "scale", call: func(ctx context.Context, api API) error {
			return api.Scale(ctx, deploy, 0, ActionOptions{Confirm: deploy.Name})
		}},
		"Rollout": {verb: "rollout", call: func(ctx context.Context, api API) error {
			return api.Rollout(ctx, deploy, "restart", 0)
		}},
		"TriggerCronJob": {verb: "trigger-cronjob", call: func(ctx context.Context, api API) error {
			_, err := api.TriggerCronJob(ctx, cron)
			return err
		}},
		"SuspendCronJob": {verb: "suspend-cronjob", call: func(ctx context.Context, api API) error {
			return api.SuspendCronJob(ctx, cron, true)
		}},
		"Cordon": {verb: "cordon", call: func(ctx context.Context, api API) error {
			return api.Cordon(ctx, node, true)
		}},
		"Drain": {verb: "drain", call: func(ctx context.Context, api API) error {
			_, err := api.Drain(ctx, node, DrainOptions{Confirm: node.Name})
			return err
		}},
		"OpenDebug": {verb: "debug", call: func(ctx context.Context, api API) error {
			_, err := api.OpenDebug(ctx, ops.DebugRequest{Cluster: "ro", Namespace: "default", Pod: "p1"})
			return err
		}},
		"OpenNodeShell": {verb: "node-shell", call: func(ctx context.Context, api API) error {
			_, err := api.OpenNodeShell(ctx, node)
			return err
		}},
		"OpenExec": {verb: "exec", call: func(ctx context.Context, api API) error {
			_, err := api.OpenExec(ctx, ops.ExecRequest{Cluster: "ro", Namespace: "default", Pod: "p1", Command: []string{"sh"}})
			return err
		}},
		"StartPortForward": {verb: "port-forward-start", call: func(ctx context.Context, api API) error {
			_, err := api.StartPortForward(ctx, forwardReq("ro"))
			return err
		}},
		"SaveForward": {verb: "port-forward-save", call: func(ctx context.Context, api API) error {
			_, err := api.SaveForward(ctx, forwardReq("ro"))
			return err
		}},
		// Saved while the cluster was writable, started after it was tagged.
		"StartSavedForward": {verb: "port-forward-start", call: func(ctx context.Context, api API) error {
			c, ok := api.(*Core)
			if !ok {
				return nil
			}
			for _, info := range c.clusters.List() {
				if info.ID != "ro" {
					continue
				}
				e, err := c.savedForwards.Add(forward.Entry{File: info.File, Context: info.Name, Namespace: "default", Kind: forward.KindPod, Name: "p1", Port: "80"})
				if err != nil {
					return nil //nolint:nilerr // the caller requires an error
				}
				_, err = api.StartSavedForward(ctx, e.ID)
				return err
			}
			return nil
		}},
	}

	// A new API method must be classified here before this test passes.
	var declared []string
	api := reflect.TypeOf((*API)(nil)).Elem()
	for i := range api.NumMethod() {
		declared = append(declared, api.Method(i).Name)
	}
	classified := slices.AppendSeq(slices.Clone(nonMutatingAPI), maps.Keys(mutating))
	require.ElementsMatch(t, declared, classified,
		"every core.API method is either refused on read-only clusters (mutating) or listed in nonMutatingAPI")

	for name, tt := range mutating {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, configMap("cm1", "default", "5"))
			// Exec bypasses the fake clients, so watch the dial itself.
			f.core.execFn = func(context.Context, *rest.Config, kubernetes.Interface, ops.ExecRequest, *ops.Session, func([]byte)) error {
				t.Error("a shell was opened on a read-only cluster")
				return nil
			}
			ro := f.clusters["ro"]
			ro.dyn.ClearActions()
			ro.kube.ClearActions()

			err := tt.call(context.Background(), f.core)

			require.Error(t, err)
			assert.Equal(t, apierr.Forbidden, codeOf(t, err))
			info, derr := f.core.Debug(context.Background())
			require.NoError(t, derr)
			assert.Zero(t, info.Sessions)
			for _, a := range append(ro.dyn.Actions(), ro.kube.Actions()...) {
				assert.Contains(t, []string{"get", "list", "watch"}, a.GetVerb(), "request sent: %s", describeAction(a))
			}
			entries := f.audit.all()
			require.Len(t, entries, 1)
			assert.Equal(t, []string{tt.verb, "ro", "error", "forbidden: cluster is read-only"},
				[]string{entries[0].Verb, entries[0].Cluster, entries[0].Result, entries[0].Error})
		})
	}
}

func describeAction(a k8stesting.Action) string {
	return a.GetVerb() + " " + a.GetResource().Resource + "/" + a.GetSubresource()
}
