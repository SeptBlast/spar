// Package core is the facade the UI talks to. It wires the cluster, cache,
// stream, ops and audit packages together and enforces Spar's safety guards:
// read-only clusters, production delete confirmation, the audit log and
// secret masking. Every error it returns is an *apierr.Error.
package core

import (
	"context"
	"time"

	"github.com/SeptBlast/spar/internal/cache"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/forward"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

// API is the backend surface bound by the desktop adapter.
type API interface {
	ListClusters(ctx context.Context) ([]cluster.Info, error)
	ConnectCluster(ctx context.Context, id string) error
	DisconnectCluster(ctx context.Context, id string) error
	SetClusterTags(ctx context.Context, id string, tags config.ClusterTags) error
	GetHotbar(ctx context.Context) ([]string, error)
	SetHotbar(ctx context.Context, ids []string) error
	ListResourceTypes(ctx context.Context, clusterID string) ([]resources.ResourceType, error)
	Subscribe(ctx context.Context, q stream.Query) (string, error)
	SubscribeObject(ctx context.Context, ref stream.ObjectRef) (string, error)
	Unsubscribe(ctx context.Context, id string) error
	Get(ctx context.Context, ref stream.ObjectRef, opts GetOptions) (*Object, error)
	Events(ctx context.Context, ref stream.ObjectRef) ([]EventItem, error)
	Apply(ctx context.Context, ref stream.ObjectRef, yaml string, resourceVersion string) (*Object, error)
	Delete(ctx context.Context, ref stream.ObjectRef, opts DeleteOptions) error
	SetDataKey(ctx context.Context, ref stream.ObjectRef, key, value, resourceVersion string) (*Object, error)
	OpenLogs(ctx context.Context, req ops.LogsRequest) (string, error)
	OpenExec(ctx context.Context, req ops.ExecRequest) (string, error)
	SessionInput(ctx context.Context, id string, data string) error
	SessionResize(ctx context.Context, id string, cols, rows uint16) error
	CloseSession(ctx context.Context, id string) error
	Scale(ctx context.Context, ref stream.ObjectRef, replicas int32, opts ActionOptions) error
	Rollout(ctx context.Context, ref stream.ObjectRef, action string, toRevision int64) error
	RolloutHistory(ctx context.Context, ref stream.ObjectRef) ([]RolloutRevision, error)
	TriggerCronJob(ctx context.Context, ref stream.ObjectRef) (string, error)
	SuspendCronJob(ctx context.Context, ref stream.ObjectRef, suspend bool) error
	Cordon(ctx context.Context, ref stream.ObjectRef, unschedulable bool) error
	DrainPreview(ctx context.Context, ref stream.ObjectRef, opts DrainOptions) (DrainPlan, error)
	Drain(ctx context.Context, ref stream.ObjectRef, opts DrainOptions) (string, error)
	DeleteMany(ctx context.Context, refs []stream.ObjectRef, opts DeleteOptions) ([]DeleteResult, error)
	NodeResources(ctx context.Context, ref stream.ObjectRef) (ResourceSummary, error)
	PodResources(ctx context.Context, ref stream.ObjectRef) (ResourceSummary, error)
	ClusterSummary(ctx context.Context, clusterID string) (ClusterSummary, error)
	// StorageSummary is a read, allowed on read-only clusters.
	StorageSummary(ctx context.Context, clusterID string, namespaces []string) (StorageSummary, error)
	// CostSummary prices pod requests; a read, allowed on read-only clusters.
	CostSummary(ctx context.Context, clusterID string, namespaces []string) (CostSummary, error)
	PodMetrics(ctx context.Context, clusterID string, namespaces []string) (map[string]Usage, error)
	// NodeMetrics and ContainerMetrics are reads, allowed on read-only clusters.
	NodeMetrics(ctx context.Context, clusterID string) (map[string]Usage, error)
	ContainerMetrics(ctx context.Context, ref stream.ObjectRef) (map[string]Usage, error)
	// MetricsSource and TestMetricsSource are reads; SetMetricsSecret changes
	// only local state. All are allowed on read-only clusters.
	MetricsSource(ctx context.Context, clusterID string) (MetricsSourceStatus, error)
	TestMetricsSource(ctx context.Context, clusterID string, src config.MetricsSource, secret string) (MetricsSourceStatus, error)
	SetMetricsSecret(ctx context.Context, clusterID, secret string, expect MetricsSecretTarget) error
	// SetAIKey saves or, with "", deletes a provider's API key; local state.
	// TestAIProvider sends one tiny request to it.
	SetAIKey(ctx context.Context, provider, key, origin string) error
	TestAIProvider(ctx context.Context, provider string) (AIProviderStatus, error)
	// PreviewAI builds an AI request and sends nothing. StartAI sends it in a
	// session. Both read the cluster only, allowed on read-only clusters.
	PreviewAI(ctx context.Context, req AIRequest) (AIPreview, error)
	StartAI(ctx context.Context, req AIRequest) (string, error)
	// CancelAIPreview stops a running PreviewAI by its CancelToken.
	CancelAIPreview(ctx context.Context, token string) error
	// QueryMetrics reads one chart; a read, allowed on read-only clusters.
	QueryMetrics(ctx context.Context, q MetricsQuery) (MetricsSeries, error)

	// GPUMetrics reads the DCGM exporter's GPUs of a node, or with no node of
	// the cluster; a read, allowed on read-only clusters.
	GPUMetrics(ctx context.Context, clusterID, node string) (GPUMetricsResult, error)
	Debug(ctx context.Context) (DebugInfo, error)
	GetSettings(ctx context.Context) (Settings, error)
	SaveSettings(ctx context.Context, s Settings) error
	ListKubeconfigFiles(ctx context.Context) ([]string, error)
	ReadKubeconfig(ctx context.Context, path string) (string, error)
	WriteKubeconfig(ctx context.Context, path, content string) error
	RenameContext(ctx context.Context, path, oldName, newName string) error
	DeleteContext(ctx context.Context, path, name string) error
	SetContextNamespace(ctx context.Context, path, name, namespace string) error
	OpenMultiLogs(ctx context.Context, req ops.MultiLogsRequest) (string, error)
	OpenDebug(ctx context.Context, req ops.DebugRequest) (string, error)
	OpenNodeShell(ctx context.Context, ref stream.ObjectRef) (string, error)
	FrontendReady(ctx context.Context) error
	StartPortForward(ctx context.Context, req forward.Request) (forward.Forward, error)
	StopPortForward(ctx context.Context, id string) error
	ListPortForwards(ctx context.Context) ([]forward.Forward, error)
	ListSavedForwards(ctx context.Context) ([]forward.Saved, error)
	SaveForward(ctx context.Context, req forward.Request) (forward.Saved, error)
	DeleteSavedForward(ctx context.Context, id string) error
	StartSavedForward(ctx context.Context, id string) (forward.Forward, error)
	// Helm (spec §5.4). Reads and previews are allowed on read-only clusters.
	HelmReleases(ctx context.Context, cluster, namespace string) ([]HelmRelease, error)
	HelmRelease(ctx context.Context, cluster, namespace, name string, revision int) (HelmReleaseDetail, error)
	HelmHistory(ctx context.Context, cluster, namespace, name string) ([]HelmRevision, error)
	HelmDiffRevisions(ctx context.Context, cluster, namespace, name string, from, to int) (HelmDiff, error)
	HelmUpgradePreview(ctx context.Context, req HelmUpgradeRequest) (HelmPlan, error)
	HelmInstallPreview(ctx context.Context, req HelmInstallRequest) (HelmPlan, error)
	HelmInstall(ctx context.Context, req HelmInstallRequest) (string, error)
	HelmUpgrade(ctx context.Context, req HelmUpgradeRequest) (string, error)
	HelmRollback(ctx context.Context, cluster, namespace, name string, revision int, opts ActionOptions) (string, error)
	HelmUninstall(ctx context.Context, cluster, namespace, name string, opts HelmUninstallOptions) (string, error)
	HelmRepos(ctx context.Context) ([]HelmRepo, error)
	HelmAddRepo(ctx context.Context, repo HelmRepoSpec) error
	HelmRemoveRepo(ctx context.Context, name string) error
	HelmUpdateRepos(ctx context.Context, names []string) error
	HelmSearchCharts(ctx context.Context, query string) ([]HelmChartVersion, error)
	HelmChartInfo(ctx context.Context, ref HelmChartRef) (HelmChartInfo, error)
	// ValidateYAML and Warnings are reads, allowed on read-only clusters.
	ValidateYAML(ctx context.Context, cluster, yaml string) (YAMLValidation, error)
	Warnings(ctx context.Context, cluster string, namespaces []string) (WarningSummary, error)
	// GitOps (spec §6.8). GitOpsDrift is allowed on read-only clusters.
	ArgoSync(ctx context.Context, ref stream.ObjectRef, opts ArgoSyncOptions) error
	ArgoRefresh(ctx context.Context, ref stream.ObjectRef, hard bool) error
	FluxReconcile(ctx context.Context, ref stream.ObjectRef, reset bool) error
	FluxSuspend(ctx context.Context, ref stream.ObjectRef, suspend bool) error
	GitOpsDrift(ctx context.Context, clusterID string) (GitOpsDrift, error)
	// Security Center (spec §6.9). All reads, allowed on read-only clusters.
	SecurityPosture(ctx context.Context, cluster string, q SecurityQuery) (SecurityPosture, error)
	SecurityFix(ctx context.Context, ref stream.ObjectRef, check string) (SecurityFix, error)
	SecurityReports(ctx context.Context, cluster, namespace string) (SecurityReports, error)
	SecurityReport(ctx context.Context, ref stream.ObjectRef) (TrivyReportDetail, error)
	// Cloud account discovery (spec §6.3). These run the user's aws, gcloud
	// or az: the UI calls them only on a button press. None dials a cluster.
	CloudScopes(ctx context.Context, id, provider string) (CloudScopeList, error)
	CloudDiscover(ctx context.Context, req CloudDiscoverRequest) (CloudDiscovery, error)
	CloudAdd(ctx context.Context, req CloudAddRequest) (CloudAddResult, error)
	CloudCancel(ctx context.Context, id string) error
}

// GetOptions tunes Get. RevealSecret returns Secret values unmasked; it is
// refused on production clusters.
type GetOptions struct {
	RevealSecret bool `json:"revealSecret"`
}

// DeleteOptions tunes Delete. On a Production cluster Confirm must equal the
// object name.
type DeleteOptions struct {
	Confirm string `json:"confirm"`
}

// Object is one object rendered for the YAML editor.
type Object struct {
	Ref             stream.ObjectRef `json:"ref"`
	YAML            string           `json:"yaml"`
	ResourceVersion string           `json:"resourceVersion"`
	Kind            string           `json:"kind"`
}

// EventItem is one core/v1 Event about an object.
type EventItem struct {
	Type     string    `json:"type"`
	Reason   string    `json:"reason"`
	Message  string    `json:"message"`
	Source   string    `json:"source"`
	Count    int32     `json:"count"`
	LastSeen time.Time `json:"lastSeen"`
}

// DebugInfo reports live backend resource counts.
type DebugInfo struct {
	// Version is the Spar release version ("dev" for a local build).
	Version         string `json:"version"`
	ActiveInformers int    `json:"activeInformers"`
	Subscriptions   int    `json:"subscriptions"`
	Sessions        int    `json:"sessions"`
	// Timings are the cold-start stages of the last informers started.
	Timings []SyncTiming `json:"timings"`
}

// SyncTiming is one informer's cold-start breakdown.
type SyncTiming = cache.SyncTiming
