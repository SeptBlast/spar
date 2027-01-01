// Package wails is the Wails v2 desktop adapter. App is the struct bound to
// the webview: it exposes one method per core.API method (Wails supplies the
// context) plus desktop-only ones such as SaveTextFile, turns every error into the JSON string of an *apierr.Error, and
// pushes every backend event on the single "spar:event" channel.
package wails

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/core"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/forward"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

// EventChannel is the one Wails event name every backend event is sent on.
const EventChannel = "spar:event"

// eventsEmit, messageDialog and saveFileDialog are the Wails runtime calls;
// tests replace them.
var (
	eventsEmit     = runtime.EventsEmit
	messageDialog  = runtime.MessageDialog
	saveFileDialog = runtime.SaveFileDialog
)

// maxFileName caps the default name offered by the save dialog.
const maxFileName = 128

// maxSaveBytes caps the content of SaveTextFile; tests shrink it.
var maxSaveBytes = 256 << 20

// callTimeout bounds every bound call; tests shorten it. Work that outlives a
// call (sessions, subscriptions) is not tied to the call's context.
var callTimeout = 30 * time.Second

// BootstrapFunc builds the backend once the Wails context exists. It matches
// core.Bootstrap with the concrete *core.Core widened to core.API.
type BootstrapFunc func(ctx context.Context, emit event.Emitter, opts core.Options) (core.API, func(), error)

// CoreBootstrap adapts core.Bootstrap to a BootstrapFunc.
func CoreBootstrap(ctx context.Context, emit event.Emitter, opts core.Options) (core.API, func(), error) {
	c, shutdown, err := core.Bootstrap(ctx, emit, opts)
	if err != nil {
		return nil, nil, err
	}
	return c, shutdown, nil
}

// App is bound to the Wails webview.
type App struct {
	boot BootstrapFunc

	mu       sync.RWMutex
	ctx      context.Context
	api      core.API
	bootErr  error
	shutdown func()
	stopOnce sync.Once
	// stopped silences the emitter once Shutdown begins: the Wails context
	// is going away and the backend may still emit while it stops.
	stopped atomic.Bool
}

// New returns an App that builds its backend with boot during Startup.
func New(boot BootstrapFunc) *App {
	return &App{boot: boot}
}

// NewWithAPI returns an App over an existing API (tests, embedding).
func NewWithAPI(api core.API) *App {
	return &App{api: api}
}

// Startup is the Wails OnStartup hook. It stores the Wails context, which
// every bound call is made with, and bootstraps the backend.
func (a *App) Startup(ctx context.Context) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ctx = ctx
	if a.boot == nil {
		return
	}
	api, shutdown, err := a.boot(ctx, func(ev event.Event) {
		if a.stopped.Load() {
			return
		}
		eventsEmit(ctx, EventChannel, ev)
	}, core.Options{Confirm: func(title, message string) bool { return confirm(ctx, title, message) }})
	if err != nil {
		a.bootErr = err
		return
	}
	a.api, a.shutdown = api, shutdown
}

// confirm shows a native dialog, outside the webview, that defaults to
// Cancel. A dialog that cannot be shown denies.
func confirm(ctx context.Context, title, message string) bool {
	const ok, cancel = "Continue", "Cancel"
	got, err := messageDialog(ctx, runtime.MessageDialogOptions{
		Type:          runtime.QuestionDialog,
		Title:         title,
		Message:       message,
		Buttons:       []string{cancel, ok},
		DefaultButton: cancel,
		CancelButton:  cancel,
	})
	if err != nil {
		slog.Error("wails: confirmation dialog", "err", err)
		return false
	}
	return got == ok
}

// Shutdown is the Wails OnShutdown hook. It is safe to call more than once.
func (a *App) Shutdown(context.Context) {
	a.stopOnce.Do(func() {
		a.stopped.Store(true)
		a.mu.RLock()
		stop := a.shutdown
		a.mu.RUnlock()
		if stop != nil {
			stop()
		}
	})
}

// backend returns the call context and API, or a JSON error when the backend
// is not available.
func (a *App) backend() (context.Context, core.API, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.bootErr != nil {
		return nil, nil, wrap(a.bootErr)
	}
	if a.api == nil {
		return nil, nil, wrap(apierr.New(apierr.Internal, "backend not started"))
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return ctx, a.api, nil
}

// wrap returns err as a plain error whose text is the JSON of its
// *apierr.Error, which is what Wails rejects the JS promise with.
func wrap(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(apierr.As(err).Error())
}

// panicErr logs a recovered panic and returns it as an Internal JSON error,
// so the JS promise still rejects with the error contract.
func panicErr(r any) error {
	slog.Error("wails: panic in bound call", "panic", r, "stack", string(debug.Stack()))
	return errors.New(apierr.New(apierr.Internal, "panic: %v", r).Error())
}

// call0 runs an API method with no result besides error.
func call0(a *App, f func(context.Context, core.API) error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = panicErr(r)
		}
	}()
	ctx, api, err := a.backend()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return wrap(f(ctx, api))
}

// call1 runs an API method with one result.
func call1[T any](a *App, f func(context.Context, core.API) (T, error)) (v T, err error) {
	defer func() {
		if r := recover(); r != nil {
			var zero T
			v, err = zero, panicErr(r)
		}
	}()
	ctx, api, err := a.backend()
	if err != nil {
		return v, err
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	v, err = f(ctx, api)
	if err != nil {
		var zero T
		return zero, wrap(err)
	}
	return v, nil
}

// ListClusters binds core.API.ListClusters.
func (a *App) ListClusters() ([]cluster.Info, error) {
	return call1(a, func(ctx context.Context, api core.API) ([]cluster.Info, error) {
		return api.ListClusters(ctx)
	})
}

// ConnectCluster binds core.API.ConnectCluster.
func (a *App) ConnectCluster(id string) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.ConnectCluster(ctx, id) })
}

// DisconnectCluster binds core.API.DisconnectCluster.
func (a *App) DisconnectCluster(id string) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.DisconnectCluster(ctx, id) })
}

// SetClusterTags binds core.API.SetClusterTags.
func (a *App) SetClusterTags(id string, tags config.ClusterTags) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.SetClusterTags(ctx, id, tags) })
}

// GetHotbar binds core.API.GetHotbar.
func (a *App) GetHotbar() ([]string, error) {
	return call1(a, func(ctx context.Context, api core.API) ([]string, error) { return api.GetHotbar(ctx) })
}

// SetHotbar binds core.API.SetHotbar.
func (a *App) SetHotbar(ids []string) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.SetHotbar(ctx, ids) })
}

// ListResourceTypes binds core.API.ListResourceTypes.
func (a *App) ListResourceTypes(clusterID string) ([]resources.ResourceType, error) {
	return call1(a, func(ctx context.Context, api core.API) ([]resources.ResourceType, error) {
		return api.ListResourceTypes(ctx, clusterID)
	})
}

// Subscribe binds core.API.Subscribe.
func (a *App) Subscribe(q stream.Query) (string, error) {
	return call1(a, func(ctx context.Context, api core.API) (string, error) { return api.Subscribe(ctx, q) })
}

// SubscribeObject binds core.API.SubscribeObject.
func (a *App) SubscribeObject(ref stream.ObjectRef) (string, error) {
	return call1(a, func(ctx context.Context, api core.API) (string, error) { return api.SubscribeObject(ctx, ref) })
}

// Unsubscribe binds core.API.Unsubscribe.
func (a *App) Unsubscribe(id string) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.Unsubscribe(ctx, id) })
}

// Get binds core.API.Get.
func (a *App) Get(ref stream.ObjectRef, opts core.GetOptions) (*core.Object, error) {
	return call1(a, func(ctx context.Context, api core.API) (*core.Object, error) { return api.Get(ctx, ref, opts) })
}

// Events binds core.API.Events.
func (a *App) Events(ref stream.ObjectRef) ([]core.EventItem, error) {
	return call1(a, func(ctx context.Context, api core.API) ([]core.EventItem, error) { return api.Events(ctx, ref) })
}

// Apply binds core.API.Apply.
func (a *App) Apply(ref stream.ObjectRef, yaml string, resourceVersion string) (*core.Object, error) {
	return call1(a, func(ctx context.Context, api core.API) (*core.Object, error) {
		return api.Apply(ctx, ref, yaml, resourceVersion)
	})
}

// SetDataKey binds core.API.SetDataKey.
func (a *App) SetDataKey(ref stream.ObjectRef, key, value, resourceVersion string) (*core.Object, error) {
	return call1(a, func(ctx context.Context, api core.API) (*core.Object, error) {
		return api.SetDataKey(ctx, ref, key, value, resourceVersion)
	})
}

// Delete binds core.API.Delete.
func (a *App) Delete(ref stream.ObjectRef, opts core.DeleteOptions) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.Delete(ctx, ref, opts) })
}

// OpenLogs binds core.API.OpenLogs.
func (a *App) OpenLogs(req ops.LogsRequest) (string, error) {
	return call1(a, func(ctx context.Context, api core.API) (string, error) { return api.OpenLogs(ctx, req) })
}

// OpenExec binds core.API.OpenExec.
func (a *App) OpenExec(req ops.ExecRequest) (string, error) {
	return call1(a, func(ctx context.Context, api core.API) (string, error) { return api.OpenExec(ctx, req) })
}

// OpenMultiLogs binds core.API.OpenMultiLogs.
func (a *App) OpenMultiLogs(req ops.MultiLogsRequest) (string, error) {
	return call1(a, func(ctx context.Context, api core.API) (string, error) { return api.OpenMultiLogs(ctx, req) })
}

// OpenDebug binds core.API.OpenDebug.
func (a *App) OpenDebug(req ops.DebugRequest) (string, error) {
	return call1(a, func(ctx context.Context, api core.API) (string, error) { return api.OpenDebug(ctx, req) })
}

// FrontendReady binds core.API.FrontendReady.
func (a *App) FrontendReady() error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.FrontendReady(ctx) })
}

// OpenNodeShell binds core.API.OpenNodeShell.
func (a *App) OpenNodeShell(ref stream.ObjectRef) (string, error) {
	return call1(a, func(ctx context.Context, api core.API) (string, error) { return api.OpenNodeShell(ctx, ref) })
}

// SessionInput binds core.API.SessionInput.
func (a *App) SessionInput(id string, data string) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.SessionInput(ctx, id, data) })
}

// SessionResize binds core.API.SessionResize.
func (a *App) SessionResize(id string, cols, rows uint16) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.SessionResize(ctx, id, cols, rows) })
}

// CloseSession binds core.API.CloseSession.
func (a *App) CloseSession(id string) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.CloseSession(ctx, id) })
}

// Scale binds core.API.Scale.
func (a *App) Scale(ref stream.ObjectRef, replicas int32, opts core.ActionOptions) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.Scale(ctx, ref, replicas, opts) })
}

// Rollout binds core.API.Rollout.
func (a *App) Rollout(ref stream.ObjectRef, action string, toRevision int64) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.Rollout(ctx, ref, action, toRevision) })
}

// RolloutHistory binds core.API.RolloutHistory.
func (a *App) RolloutHistory(ref stream.ObjectRef) ([]core.RolloutRevision, error) {
	return call1(a, func(ctx context.Context, api core.API) ([]core.RolloutRevision, error) {
		return api.RolloutHistory(ctx, ref)
	})
}

// TriggerCronJob binds core.API.TriggerCronJob.
func (a *App) TriggerCronJob(ref stream.ObjectRef) (string, error) {
	return call1(a, func(ctx context.Context, api core.API) (string, error) { return api.TriggerCronJob(ctx, ref) })
}

// SuspendCronJob binds core.API.SuspendCronJob.
func (a *App) SuspendCronJob(ref stream.ObjectRef, suspend bool) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.SuspendCronJob(ctx, ref, suspend) })
}

// Cordon binds core.API.Cordon.
func (a *App) Cordon(ref stream.ObjectRef, unschedulable bool) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.Cordon(ctx, ref, unschedulable) })
}

// DrainPreview binds core.API.DrainPreview.
func (a *App) DrainPreview(ref stream.ObjectRef, opts core.DrainOptions) (core.DrainPlan, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.DrainPlan, error) {
		return api.DrainPreview(ctx, ref, opts)
	})
}

// Drain binds core.API.Drain.
func (a *App) Drain(ref stream.ObjectRef, opts core.DrainOptions) (string, error) {
	return call1(a, func(ctx context.Context, api core.API) (string, error) { return api.Drain(ctx, ref, opts) })
}

// DeleteMany binds core.API.DeleteMany.
func (a *App) DeleteMany(refs []stream.ObjectRef, opts core.DeleteOptions) ([]core.DeleteResult, error) {
	return call1(a, func(ctx context.Context, api core.API) ([]core.DeleteResult, error) {
		return api.DeleteMany(ctx, refs, opts)
	})
}

// NodeResources binds core.API.NodeResources.
func (a *App) NodeResources(ref stream.ObjectRef) (core.ResourceSummary, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.ResourceSummary, error) {
		return api.NodeResources(ctx, ref)
	})
}

// PodResources binds core.API.PodResources.
func (a *App) PodResources(ref stream.ObjectRef) (core.ResourceSummary, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.ResourceSummary, error) {
		return api.PodResources(ctx, ref)
	})
}

// ClusterSummary binds core.API.ClusterSummary.
func (a *App) ClusterSummary(clusterID string) (core.ClusterSummary, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.ClusterSummary, error) {
		return api.ClusterSummary(ctx, clusterID)
	})
}

// PodMetrics binds core.API.PodMetrics.
func (a *App) PodMetrics(clusterID string, namespaces []string) (map[string]core.Usage, error) {
	return call1(a, func(ctx context.Context, api core.API) (map[string]core.Usage, error) {
		return api.PodMetrics(ctx, clusterID, namespaces)
	})
}

// NodeMetrics binds core.API.NodeMetrics.
func (a *App) NodeMetrics(clusterID string) (map[string]core.Usage, error) {
	return call1(a, func(ctx context.Context, api core.API) (map[string]core.Usage, error) {
		return api.NodeMetrics(ctx, clusterID)
	})
}

// ContainerMetrics binds core.API.ContainerMetrics.
func (a *App) ContainerMetrics(ref stream.ObjectRef) (map[string]core.Usage, error) {
	return call1(a, func(ctx context.Context, api core.API) (map[string]core.Usage, error) {
		return api.ContainerMetrics(ctx, ref)
	})
}

// MetricsSource binds core.API.MetricsSource.
func (a *App) MetricsSource(clusterID string) (core.MetricsSourceStatus, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.MetricsSourceStatus, error) {
		return api.MetricsSource(ctx, clusterID)
	})
}

// TestMetricsSource binds core.API.TestMetricsSource.
func (a *App) TestMetricsSource(clusterID string, src config.MetricsSource, secret string) (core.MetricsSourceStatus, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.MetricsSourceStatus, error) {
		return api.TestMetricsSource(ctx, clusterID, src, secret)
	})
}

// QueryMetrics binds core.API.QueryMetrics.
func (a *App) QueryMetrics(q core.MetricsQuery) (core.MetricsSeries, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.MetricsSeries, error) {
		return api.QueryMetrics(ctx, q)
	})
}

// GPUMetrics binds core.API.GPUMetrics.
func (a *App) GPUMetrics(clusterID, node string) (core.GPUMetricsResult, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.GPUMetricsResult, error) {
		return api.GPUMetrics(ctx, clusterID, node)
	})
}

// SetMetricsSecret binds core.API.SetMetricsSecret.
func (a *App) SetMetricsSecret(clusterID, secret string, expect core.MetricsSecretTarget) error {
	return call0(a, func(ctx context.Context, api core.API) error {
		return api.SetMetricsSecret(ctx, clusterID, secret, expect)
	})
}

// SetAIKey binds core.API.SetAIKey.
func (a *App) SetAIKey(provider, key, origin string) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.SetAIKey(ctx, provider, key, origin) })
}

// TestAIProvider binds core.API.TestAIProvider.
func (a *App) TestAIProvider(provider string) (core.AIProviderStatus, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.AIProviderStatus, error) {
		return api.TestAIProvider(ctx, provider)
	})
}

// PreviewAI binds core.API.PreviewAI.
func (a *App) PreviewAI(req core.AIRequest) (core.AIPreview, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.AIPreview, error) { return api.PreviewAI(ctx, req) })
}

// StartAI binds core.API.StartAI.
func (a *App) StartAI(req core.AIRequest) (string, error) {
	return call1(a, func(ctx context.Context, api core.API) (string, error) { return api.StartAI(ctx, req) })
}

// CancelAIPreview binds core.API.CancelAIPreview.
func (a *App) CancelAIPreview(token string) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.CancelAIPreview(ctx, token) })
}

// Debug binds core.API.Debug.
func (a *App) Debug() (core.DebugInfo, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.DebugInfo, error) { return api.Debug(ctx) })
}

// GetSettings binds core.API.GetSettings.
func (a *App) GetSettings() (core.Settings, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.Settings, error) { return api.GetSettings(ctx) })
}

// SaveSettings binds core.API.SaveSettings.
func (a *App) SaveSettings(s core.Settings) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.SaveSettings(ctx, s) })
}

// ListKubeconfigFiles binds core.API.ListKubeconfigFiles.
func (a *App) ListKubeconfigFiles() ([]string, error) {
	return call1(a, func(ctx context.Context, api core.API) ([]string, error) { return api.ListKubeconfigFiles(ctx) })
}

// ReadKubeconfig binds core.API.ReadKubeconfig.
func (a *App) ReadKubeconfig(path string) (string, error) {
	return call1(a, func(ctx context.Context, api core.API) (string, error) { return api.ReadKubeconfig(ctx, path) })
}

// WriteKubeconfig binds core.API.WriteKubeconfig.
func (a *App) WriteKubeconfig(path, content string) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.WriteKubeconfig(ctx, path, content) })
}

// RenameContext binds core.API.RenameContext.
func (a *App) RenameContext(path, oldName, newName string) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.RenameContext(ctx, path, oldName, newName) })
}

// DeleteContext binds core.API.DeleteContext.
func (a *App) DeleteContext(path, name string) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.DeleteContext(ctx, path, name) })
}

// SetContextNamespace binds core.API.SetContextNamespace.
func (a *App) SetContextNamespace(path, name, namespace string) error {
	return call0(a, func(ctx context.Context, api core.API) error {
		return api.SetContextNamespace(ctx, path, name, namespace)
	})
}

// StartPortForward binds core.API.StartPortForward.
func (a *App) StartPortForward(req forward.Request) (forward.Forward, error) {
	return call1(a, func(ctx context.Context, api core.API) (forward.Forward, error) {
		return api.StartPortForward(ctx, req)
	})
}

// StopPortForward binds core.API.StopPortForward.
func (a *App) StopPortForward(id string) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.StopPortForward(ctx, id) })
}

// ListPortForwards binds core.API.ListPortForwards.
func (a *App) ListPortForwards() ([]forward.Forward, error) {
	return call1(a, func(ctx context.Context, api core.API) ([]forward.Forward, error) {
		return api.ListPortForwards(ctx)
	})
}

// ListSavedForwards binds core.API.ListSavedForwards.
func (a *App) ListSavedForwards() ([]forward.Saved, error) {
	return call1(a, func(ctx context.Context, api core.API) ([]forward.Saved, error) {
		return api.ListSavedForwards(ctx)
	})
}

// SaveForward binds core.API.SaveForward.
func (a *App) SaveForward(req forward.Request) (forward.Saved, error) {
	return call1(a, func(ctx context.Context, api core.API) (forward.Saved, error) { return api.SaveForward(ctx, req) })
}

// DeleteSavedForward binds core.API.DeleteSavedForward.
func (a *App) DeleteSavedForward(id string) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.DeleteSavedForward(ctx, id) })
}

// StartSavedForward binds core.API.StartSavedForward.
func (a *App) StartSavedForward(id string) (forward.Forward, error) {
	return call1(a, func(ctx context.Context, api core.API) (forward.Forward, error) {
		return api.StartSavedForward(ctx, id)
	})
}

// HelmReleases binds core.API.HelmReleases.
func (a *App) HelmReleases(cluster, namespace string) ([]core.HelmRelease, error) {
	return call1(a, func(ctx context.Context, api core.API) ([]core.HelmRelease, error) {
		return api.HelmReleases(ctx, cluster, namespace)
	})
}

// HelmRelease binds core.API.HelmRelease.
func (a *App) HelmRelease(cluster, namespace, name string, revision int) (core.HelmReleaseDetail, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.HelmReleaseDetail, error) {
		return api.HelmRelease(ctx, cluster, namespace, name, revision)
	})
}

// HelmHistory binds core.API.HelmHistory.
func (a *App) HelmHistory(cluster, namespace, name string) ([]core.HelmRevision, error) {
	return call1(a, func(ctx context.Context, api core.API) ([]core.HelmRevision, error) {
		return api.HelmHistory(ctx, cluster, namespace, name)
	})
}

// HelmDiffRevisions binds core.API.HelmDiffRevisions.
func (a *App) HelmDiffRevisions(cluster, namespace, name string, from, to int) (core.HelmDiff, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.HelmDiff, error) {
		return api.HelmDiffRevisions(ctx, cluster, namespace, name, from, to)
	})
}

// HelmUpgradePreview binds core.API.HelmUpgradePreview.
func (a *App) HelmUpgradePreview(req core.HelmUpgradeRequest) (core.HelmPlan, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.HelmPlan, error) {
		return api.HelmUpgradePreview(ctx, req)
	})
}

// HelmInstallPreview binds core.API.HelmInstallPreview.
func (a *App) HelmInstallPreview(req core.HelmInstallRequest) (core.HelmPlan, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.HelmPlan, error) {
		return api.HelmInstallPreview(ctx, req)
	})
}

// HelmInstall binds core.API.HelmInstall.
func (a *App) HelmInstall(req core.HelmInstallRequest) (string, error) {
	return call1(a, func(ctx context.Context, api core.API) (string, error) {
		return api.HelmInstall(ctx, req)
	})
}

// HelmUpgrade binds core.API.HelmUpgrade.
func (a *App) HelmUpgrade(req core.HelmUpgradeRequest) (string, error) {
	return call1(a, func(ctx context.Context, api core.API) (string, error) {
		return api.HelmUpgrade(ctx, req)
	})
}

// HelmRollback binds core.API.HelmRollback.
func (a *App) HelmRollback(cluster, namespace, name string, revision int, opts core.ActionOptions) (string, error) {
	return call1(a, func(ctx context.Context, api core.API) (string, error) {
		return api.HelmRollback(ctx, cluster, namespace, name, revision, opts)
	})
}

// HelmUninstall binds core.API.HelmUninstall.
func (a *App) HelmUninstall(cluster, namespace, name string, opts core.HelmUninstallOptions) (string, error) {
	return call1(a, func(ctx context.Context, api core.API) (string, error) {
		return api.HelmUninstall(ctx, cluster, namespace, name, opts)
	})
}

// HelmRepos binds core.API.HelmRepos.
func (a *App) HelmRepos() ([]core.HelmRepo, error) {
	return call1(a, func(ctx context.Context, api core.API) ([]core.HelmRepo, error) {
		return api.HelmRepos(ctx)
	})
}

// HelmAddRepo binds core.API.HelmAddRepo.
func (a *App) HelmAddRepo(repo core.HelmRepoSpec) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.HelmAddRepo(ctx, repo) })
}

// HelmRemoveRepo binds core.API.HelmRemoveRepo.
func (a *App) HelmRemoveRepo(name string) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.HelmRemoveRepo(ctx, name) })
}

// HelmUpdateRepos binds core.API.HelmUpdateRepos.
func (a *App) HelmUpdateRepos(names []string) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.HelmUpdateRepos(ctx, names) })
}

// HelmSearchCharts binds core.API.HelmSearchCharts.
func (a *App) HelmSearchCharts(query string) ([]core.HelmChartVersion, error) {
	return call1(a, func(ctx context.Context, api core.API) ([]core.HelmChartVersion, error) {
		return api.HelmSearchCharts(ctx, query)
	})
}

// HelmChartInfo binds core.API.HelmChartInfo.
func (a *App) HelmChartInfo(ref core.HelmChartRef) (core.HelmChartInfo, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.HelmChartInfo, error) {
		return api.HelmChartInfo(ctx, ref)
	})
}

// SecurityPosture binds core.API.SecurityPosture.
func (a *App) SecurityPosture(cluster string, q core.SecurityQuery) (core.SecurityPosture, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.SecurityPosture, error) {
		return api.SecurityPosture(ctx, cluster, q)
	})
}

// SecurityFix binds core.API.SecurityFix.
func (a *App) SecurityFix(ref stream.ObjectRef, check string) (core.SecurityFix, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.SecurityFix, error) {
		return api.SecurityFix(ctx, ref, check)
	})
}

// SecurityReports binds core.API.SecurityReports.
func (a *App) SecurityReports(cluster, namespace string) (core.SecurityReports, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.SecurityReports, error) {
		return api.SecurityReports(ctx, cluster, namespace)
	})
}

// SecurityReport binds core.API.SecurityReport.
func (a *App) SecurityReport(ref stream.ObjectRef) (core.TrivyReportDetail, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.TrivyReportDetail, error) {
		return api.SecurityReport(ctx, ref)
	})
}

// SaveTextFile asks the user where to save content with a native dialog (the
// webview cannot download files) and writes it there, readable by the user
// only. saved is false when the user cancels. It is desktop-only, not part of
// core.API, and has no timeout because it waits for the user.
func (a *App) SaveTextFile(defaultName, content string) (saved bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			saved, err = false, panicErr(r)
		}
	}()
	if len(content) > maxSaveBytes {
		return false, wrap(apierr.New(apierr.Invalid, "content is too large to save (%d bytes, limit %d)", len(content), maxSaveBytes))
	}
	a.mu.RLock()
	ctx := a.ctx
	a.mu.RUnlock()
	if ctx == nil {
		return false, wrap(apierr.New(apierr.Internal, "backend not started"))
	}
	path, err := saveFileDialog(ctx, runtime.SaveDialogOptions{
		DefaultFilename:      fileName(defaultName),
		Filters:              []runtime.FileFilter{{DisplayName: "Log files", Pattern: "*.log;*.txt"}},
		CanCreateDirectories: true,
	})
	if err != nil {
		return false, wrap(apierr.New(apierr.Internal, "save dialog: %v", err))
	}
	if path == "" {
		return false, nil
	}
	if err := writePrivateFile(path, content); err != nil {
		return false, wrap(apierr.New(apierr.Internal, "save file: %v", err))
	}
	return true, nil
}

// fileName reduces name to a safe default file name: ASCII letters, digits,
// '.', '_' and '-', not hidden, at most maxFileName long (keeping a short
// extension).
func fileName(name string) string {
	name = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			return r
		}
		return '_'
	}, name)
	name = strings.TrimLeft(name, ".")
	if name == "" {
		return "spar.log"
	}
	if len(name) <= maxFileName {
		return name
	}
	ext := filepath.Ext(name)
	if len(ext) > 16 {
		ext = ""
	}
	return name[:maxFileName-len(ext)] + ext
}

// writePrivateFile atomically replaces path with content at mode 0600: a
// failure leaves any existing file untouched.
func writePrivateFile(path, content string) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".spar-save-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	// CreateTemp's 0600 is subject to the umask.
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// ValidateYAML binds core.API.ValidateYAML.
func (a *App) ValidateYAML(cluster, yaml string) (core.YAMLValidation, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.YAMLValidation, error) {
		return api.ValidateYAML(ctx, cluster, yaml)
	})
}

// StorageSummary binds core.API.StorageSummary.
func (a *App) StorageSummary(cluster string, namespaces []string) (core.StorageSummary, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.StorageSummary, error) {
		return api.StorageSummary(ctx, cluster, namespaces)
	})
}

// Warnings binds core.API.Warnings.
func (a *App) Warnings(cluster string, namespaces []string) (core.WarningSummary, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.WarningSummary, error) {
		return api.Warnings(ctx, cluster, namespaces)
	})
}

// ArgoSync binds core.API.ArgoSync.
func (a *App) ArgoSync(ref stream.ObjectRef, opts core.ArgoSyncOptions) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.ArgoSync(ctx, ref, opts) })
}

// ArgoRefresh binds core.API.ArgoRefresh.
func (a *App) ArgoRefresh(ref stream.ObjectRef, hard bool) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.ArgoRefresh(ctx, ref, hard) })
}

// FluxReconcile binds core.API.FluxReconcile.
func (a *App) FluxReconcile(ref stream.ObjectRef, reset bool) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.FluxReconcile(ctx, ref, reset) })
}

// FluxSuspend binds core.API.FluxSuspend.
func (a *App) FluxSuspend(ref stream.ObjectRef, suspend bool) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.FluxSuspend(ctx, ref, suspend) })
}

// GitOpsDrift binds core.API.GitOpsDrift.
func (a *App) GitOpsDrift(clusterID string) (core.GitOpsDrift, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.GitOpsDrift, error) {
		return api.GitOpsDrift(ctx, clusterID)
	})
}

// CloudScopes binds core.API.CloudScopes.
func (a *App) CloudScopes(id, provider string) (core.CloudScopeList, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.CloudScopeList, error) {
		return api.CloudScopes(ctx, id, provider)
	})
}

// CloudDiscover binds core.API.CloudDiscover.
func (a *App) CloudDiscover(req core.CloudDiscoverRequest) (core.CloudDiscovery, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.CloudDiscovery, error) {
		return api.CloudDiscover(ctx, req)
	})
}

// CloudAdd binds core.API.CloudAdd.
func (a *App) CloudAdd(req core.CloudAddRequest) (core.CloudAddResult, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.CloudAddResult, error) {
		return api.CloudAdd(ctx, req)
	})
}

// CloudCancel binds core.API.CloudCancel.
func (a *App) CloudCancel(id string) error {
	return call0(a, func(ctx context.Context, api core.API) error { return api.CloudCancel(ctx, id) })
}

// CostSummary binds core.API.CostSummary.
func (a *App) CostSummary(cluster string, namespaces []string) (core.CostSummary, error) {
	return call1(a, func(ctx context.Context, api core.API) (core.CostSummary, error) {
		return api.CostSummary(ctx, cluster, namespaces)
	})
}
