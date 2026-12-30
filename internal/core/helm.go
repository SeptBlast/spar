package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"helm.sh/helm/v4/pkg/action"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/release/common"
	"helm.sh/helm/v4/pkg/storage/driver"
	utilrand "k8s.io/apimachinery/pkg/util/rand"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/applog"
	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/helm"
	"github.com/SeptBlast/spar/internal/ops"
)

// HelmRelease is helm.Release.
type HelmRelease = helm.Release

// HelmReleaseDetail is helm.ReleaseDetail.
type HelmReleaseDetail = helm.ReleaseDetail

// HelmRevision is helm.Revision.
type HelmRevision = helm.Revision

// HelmDiff is helm.Diff.
type HelmDiff = helm.Diff

// HelmPlan is helm.Plan.
type HelmPlan = helm.Plan

// HelmInstallRequest is helm.InstallRequest.
type HelmInstallRequest = helm.InstallRequest

// HelmUpgradeRequest is helm.UpgradeRequest.
type HelmUpgradeRequest = helm.UpgradeRequest

// HelmUninstallOptions is helm.UninstallOptions.
type HelmUninstallOptions = helm.UninstallOptions

// HelmRepo is helm.Repo.
type HelmRepo = helm.Repo

// HelmRepoSpec is helm.RepoSpec.
type HelmRepoSpec = helm.RepoSpec

// HelmChartVersion is helm.ChartVersion.
type HelmChartVersion = helm.ChartVersion

// HelmChartRef is helm.ChartRef.
type HelmChartRef = helm.ChartRef

// HelmChartInfo is helm.ChartInfo.
type HelmChartInfo = helm.ChartInfo

// helmSession is the session kind of a Helm install, upgrade, rollback or
// uninstall.
const helmSession = "helm"

// helmConflicts are the SDK errors that are conflicts.
var helmConflicts = []string{"another operation (install/upgrade/rollback) is in progress", "cannot reuse a name"}

// helmChangedMessage refuses an apply whose preview is out of date.
const helmChangedMessage = "the chart or the release changed since the preview; preview again"

// helmActionConfig is the Helm configuration of a connection.
func helmActionConfig(conn *cluster.Conn, namespace string, gate *helm.Gate) (*action.Configuration, error) {
	return helm.NewConfiguration(conn.REST, conn.Kube, namespace, gate)
}

// helmError classifies the failure of a Helm action on conn.
func (c *Core) helmError(id string, conn *cluster.Conn, err error) error {
	if err == nil {
		return nil
	}
	// Spar's own errors (values, repositories, charts) say nothing about the
	// cluster's credentials.
	var ae *apierr.Error
	switch {
	case errors.As(err, &ae):
		return ae
	case errors.Is(err, driver.ErrReleaseNotFound):
		return apierr.New(apierr.NotFound, "release not found")
	case errors.Is(err, driver.ErrNoDeployedReleases):
		return apierr.New(apierr.Invalid, "%v", err)
	default:
		for _, s := range helmConflicts {
			if strings.Contains(err.Error(), s) {
				return apierr.New(apierr.Conflict, "%v", err)
			}
		}
	}
	e := c.apiError(id, conn, err)
	if e.Code == apierr.Internal {
		// Rendering and validation failures are about the chart or values.
		return apierr.New(apierr.Invalid, "%s", e.Message)
	}
	return e
}

// helmCluster is the connection and Helm configuration of a release's
// namespace. It never dials.
func (c *Core) helmCluster(ctx context.Context, clusterID, namespace string) (*cluster.Conn, *action.Configuration, error) {
	conn, err := c.conn(ctx, clusterID)
	if err != nil {
		return nil, nil, err
	}
	cfg, err := c.helmConfig(conn, namespace, helm.NewGate(ctx.Err))
	if err != nil {
		return nil, nil, wrap(err)
	}
	return conn, cfg, nil
}

// helmReleaseCluster is helmCluster for a call about one release.
func (c *Core) helmReleaseCluster(ctx context.Context, clusterID, namespace, name string) (*cluster.Conn, *action.Configuration, error) {
	if namespace == "" || name == "" {
		return nil, nil, apierr.New(apierr.Invalid, "namespace and release name are required")
	}
	return c.helmCluster(ctx, clusterID, namespace)
}

// HelmReleases lists the latest revision of every release in namespace, or
// in all namespaces when it is empty.
func (c *Core) HelmReleases(ctx context.Context, clusterID, namespace string) ([]HelmRelease, error) {
	conn, cfg, err := c.helmCluster(ctx, clusterID, namespace)
	if err != nil {
		return nil, err
	}
	out, err := helm.List(cfg)
	return out, c.helmError(clusterID, conn, err)
}

// HelmRelease returns one revision of a release (0: the latest). Secret
// values in its manifest are masked.
func (c *Core) HelmRelease(ctx context.Context, clusterID, namespace, name string, revision int) (HelmReleaseDetail, error) {
	conn, cfg, err := c.helmReleaseCluster(ctx, clusterID, namespace, name)
	if err != nil {
		return HelmReleaseDetail{}, err
	}
	d, err := helm.Get(cfg, name, revision)
	return d, c.helmError(clusterID, conn, err)
}

// HelmHistory returns the stored revisions of a release, newest first.
func (c *Core) HelmHistory(ctx context.Context, clusterID, namespace, name string) ([]HelmRevision, error) {
	conn, cfg, err := c.helmReleaseCluster(ctx, clusterID, namespace, name)
	if err != nil {
		return nil, err
	}
	out, err := helm.History(cfg, name)
	return out, c.helmError(clusterID, conn, err)
}

// HelmDiffRevisions compares the values and manifests of two revisions.
func (c *Core) HelmDiffRevisions(ctx context.Context, clusterID, namespace, name string, from, to int) (HelmDiff, error) {
	conn, cfg, err := c.helmReleaseCluster(ctx, clusterID, namespace, name)
	if err != nil {
		return HelmDiff{}, err
	}
	d, err := helm.DiffRevisions(cfg, name, from, to)
	return d, c.helmError(clusterID, conn, err)
}

// HelmUpgradePreview renders an upgrade with a server-side dry run. It
// changes nothing, so it is allowed on read-only clusters.
func (c *Core) HelmUpgradePreview(ctx context.Context, req HelmUpgradeRequest) (HelmPlan, error) {
	conn, cfg, err := c.helmReleaseCluster(ctx, req.Cluster, req.Namespace, req.Release)
	if err != nil {
		return HelmPlan{}, err
	}
	archive, err := c.helmStore.Fetch(HelmChartRef{Chart: req.Chart, Version: req.Version})
	if err != nil {
		return HelmPlan{}, wrap(err)
	}
	return c.upgradePlan(ctx, conn, cfg, archive, req)
}

func (c *Core) upgradePlan(ctx context.Context, conn *cluster.Conn, cfg *action.Configuration, archive *helm.Archive, req HelmUpgradeRequest) (HelmPlan, error) {
	ch, err := archive.Load()
	if err != nil {
		return HelmPlan{}, wrap(err)
	}
	p, err := helm.PreviewUpgrade(ctx, cfg, ch, req)
	p.Version, p.ChartDigest = archive.Version, archive.Digest
	return p, c.helmError(req.Cluster, conn, err)
}

// HelmInstallPreview renders an install with a server-side dry run. It
// changes nothing, so it is allowed on read-only clusters.
func (c *Core) HelmInstallPreview(ctx context.Context, req HelmInstallRequest) (HelmPlan, error) {
	conn, cfg, err := c.helmReleaseCluster(ctx, req.Cluster, req.Namespace, req.Release)
	if err != nil {
		return HelmPlan{}, err
	}
	archive, err := c.helmStore.Fetch(HelmChartRef{Chart: req.Chart, Version: req.Version})
	if err != nil {
		return HelmPlan{}, wrap(err)
	}
	return c.installPlan(ctx, conn, cfg, archive, req)
}

func (c *Core) installPlan(ctx context.Context, conn *cluster.Conn, cfg *action.Configuration, archive *helm.Archive, req HelmInstallRequest) (HelmPlan, error) {
	ch, err := archive.Load()
	if err != nil {
		return HelmPlan{}, wrap(err)
	}
	p, err := helm.PreviewInstall(ctx, cfg, ch, req)
	p.Version, p.ChartDigest = archive.Version, archive.Digest
	return p, c.helmError(req.Cluster, conn, err)
}

// previewed is what a request brought back from its preview.
type previewed struct {
	digest, deployed string
	revision         int
}

// checkedChart fetches the chart of an install or upgrade and reads the
// release's state: the apply uses exactly these. A request from a preview
// (with a digest) is refused when either differs from the preview's.
func (c *Core) checkedChart(clusterID string, conn *cluster.Conn, cfg *action.Configuration, release string,
	ref HelmChartRef, seen previewed) (*helm.Archive, helm.State, error) {
	archive, err := c.helmStore.Fetch(ref)
	if err != nil {
		return nil, helm.State{}, wrap(err)
	}
	// Refuses a chart that cannot be installed before a session starts.
	if _, err := archive.Load(); err != nil {
		return nil, helm.State{}, wrap(err)
	}
	latest, err := helm.Latest(cfg, release)
	if err != nil {
		return nil, helm.State{}, c.helmError(clusterID, conn, err)
	}
	if seen.digest != "" && (seen.digest != archive.Digest || seen.revision != latest.Revision || seen.deployed != latest.Deployed) {
		return nil, helm.State{}, apierr.New(apierr.Conflict, helmChangedMessage)
	}
	return archive, latest, nil
}

// loadUnchanged loads the checked chart if the release is still as checked.
func loadUnchanged(cfg *action.Configuration, release string, checked helm.State, archive *helm.Archive) (*chart.Chart, error) {
	latest, err := helm.Latest(cfg, release)
	if err != nil {
		return nil, err
	}
	if latest.Revision != checked.Revision || latest.Deployed != checked.Deployed {
		return nil, apierr.New(apierr.Conflict, helmChangedMessage)
	}
	return archive.Load()
}

// helmOp is one audited Helm mutation: its start and its outcome each get an
// audit entry, which never holds values or manifests.
type helmOp struct {
	c                                 *Core
	verb, cluster, namespace, release string
	// detail names the chart, version and revision.
	detail string
	// own tells which revision the action made.
	own helm.Own
	// undoFrom, when set, undoes a failure (RollbackOnFailure).
	undoFrom *helmRecover
	// page is the UI page that asked for the action.
	page uint64
	// recorded is the revision that holds the action's release after a failed
	// attempt was recorded; 0 when nothing was.
	recorded int
}

// errHelmStopped is the failure of an action whose SDK call reports success
// although the gate turned requests away.
var errHelmStopped = apierr.New(apierr.Conflict, "stopped before every change was made")

// attempt runs one SDK action and records what a failed or stopped one left.
func (o *helmOp) attempt(cfg *action.Configuration, gate *helm.Gate, own helm.Own, run func() error) error {
	before, err := helm.Before(cfg, o.release)
	if err != nil {
		return err
	}
	if err = gate.Err(); err == nil {
		err = run()
	}
	if err == nil && gate.Refused() {
		err = errHelmStopped
	}
	// A release that moved on got no write: there is nothing to record.
	if err != nil && !errors.Is(err, helm.ErrMoved) {
		// The reason is stored in the release, which values must not reach.
		why := "Spar: the action failed or was stopped before it finished"
		recorded, aerr := helm.Abandon(cfg, o.release, before, own, gate.Refused(), why)
		o.recorded = recorded
		if aerr != nil {
			slog.Error("core: recording a failed helm action", "cluster", o.cluster, "release", o.release, "err", aerr)
		}
	}
	return err
}

func (o *helmOp) record(detail string, err error) {
	o.c.recordEntry(audit.Entry{
		Cluster: o.cluster, Verb: o.verb, Group: "helm.sh", Resource: "releases",
		Namespace: o.namespace, Name: o.release, Detail: detail,
	}, err)
}

// refused audits an action that was not started.
func (o *helmOp) refused(err error) {
	if err != nil {
		o.record("start "+o.detail, err)
	}
}

// write is the connection and configuration for the mutation. Read-only
// clusters are refused before anything is contacted.
func (o *helmOp) write(ctx context.Context) (*cluster.Conn, *action.Configuration, error) {
	if o.c.tags(o.cluster).ReadOnly {
		return nil, nil, apierr.New(apierr.Forbidden, readOnlyMessage)
	}
	return o.c.helmReleaseCluster(ctx, o.cluster, o.namespace, o.release)
}

// helmResult is what a finished action reports.
type helmResult struct {
	// detail replaces helmOp.detail in the outcome's audit entry.
	detail string
	// message is the last progress line but one.
	message string
	// revision is the one in detail.
	revision int
}

// helmRun performs an action with a configuration that stops with ctx.
type helmRun func(ctx context.Context, cfg *action.Configuration, line func(string, ...any)) (helmResult, error)

// permit refuses further writes once ctx ends, the cluster turns read-only or
// its connection is closed or replaced.
func (o *helmOp) permit(ctx context.Context, conn *cluster.Conn) func() error {
	return func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if o.c.tags(o.cluster).ReadOnly {
			return apierr.New(apierr.Forbidden, readOnlyMessage)
		}
		if cur, ok := o.c.clusters.Get(o.cluster); !ok || cur != conn {
			return apierr.New(apierr.Unreachable, "cluster %q was disconnected", o.cluster)
		}
		return nil
	}
}

// start runs the action in a session whose progress arrives as session-data
// lines; a successful one ends with "done". Closing the session stops the
// action: no further request is sent, and the session ends once the SDK has
// recorded the outcome. A page that reloaded since it asked gets no session.
func (o *helmOp) start(conn *cluster.Conn, run helmRun) (string, error) {
	c := o.c
	// The session is reserved before anything changes and waits to be told
	// whether to go on.
	ready := make(chan bool, 1)
	ok := false
	defer func() { ready <- ok }()
	id, err := c.startSession(o.page, o.cluster, helmSession, func(ctx context.Context, s *ops.Session) error {
		if !<-ready {
			return nil
		}
		line := func(format string, args ...any) {
			c.emit(event.Event{Type: "session-data", SessionID: s.ID, Lines: []string{fmt.Sprintf(format, args...)}})
		}
		gate := helm.NewGate(o.permit(ctx, conn))
		var res helmResult
		cfg, err := c.helmConfig(conn, o.namespace, gate)
		if err == nil {
			err = o.attempt(cfg, gate, o.own, func() (err error) {
				res, err = run(ctx, cfg, line)
				return err
			})
		}
		switch {
		case res.detail == "":
			res.detail = o.detail
		case err != nil && o.recorded > 0:
			// A refused release may have been moved to another revision.
			res.detail = strings.Replace(res.detail, " revision="+strconv.Itoa(res.revision), " revision="+strconv.Itoa(o.recorded), 1)
		}
		if err == nil {
			o.record("completed "+res.detail, nil)
			line("%s", res.message)
			line("done")
			return nil
		}
		cancelled := ctx.Err() != nil
		classified := apierr.As(c.helmError(o.cluster, conn, err))
		var undone helmUndo
		if o.undoFrom != nil {
			undone = o.undo(s.ID, conn, line)
		}
		detail := strings.TrimSpace(res.detail + " " + undone.detail)
		if cancelled {
			o.record("cancelled "+detail, apierr.New(apierr.Conflict, "cancelled"))
			if undone.message == "" {
				return ctx.Err()
			}
			return apierr.New(apierr.Conflict, "cancelled; %s", undone.message)
		}
		o.record("failed "+detail, classified)
		if undone.message != "" {
			return apierr.New(classified.Code, "%s; %s", classified.Message, undone.message)
		}
		return classified
	})
	if err != nil {
		return "", wrap(err)
	}
	// As in OpenExec: a concurrent read-only tag either is seen here or finds
	// the session to close.
	if c.tags(o.cluster).ReadOnly {
		_ = c.sessions.Close(id)
		return "", apierr.New(apierr.Forbidden, readOnlyMessage)
	}
	if _, err := c.keepSession(id, o.cluster, conn); err != nil {
		return "", err
	}
	// Before the session may go on, so no outcome is audited first.
	o.record("start "+o.detail, nil)
	ok = true
	return id, nil
}

// helmRecover is what RollbackOnFailure needs to undo a failed action.
type helmRecover struct {
	// revision is the release's latest before the action; 0 for an install.
	revision int
	timeout  time.Duration
}

// helmUndo says what became of a failed action, for the user and the audit
// log.
type helmUndo struct{ message, detail string }

// helmRecovery is a running automatic rollback or uninstall, which a second
// Stop, a disconnect, a read-only tag or a page reload cancels.
type helmRecovery struct {
	cluster string
	cancel  context.CancelFunc
}

// stopRecovery cancels the automatic undo of a session, or of every session of
// a cluster.
func (c *Core) stopRecovery(session, clusterID string) {
	c.recoveryMu.Lock()
	defer c.recoveryMu.Unlock()
	for id, r := range c.recoveries {
		if id == session || r.cluster == clusterID {
			r.cancel()
		}
	}
}

// stopRecoveries cancels every automatic undo.
func (c *Core) stopRecoveries() {
	c.recoveryMu.Lock()
	defer c.recoveryMu.Unlock()
	for _, r := range c.recoveries {
		r.cancel()
	}
}

// undo uninstalls a failed install, or rolls a failed upgrade back, at most
// once and with a wait of its own. Only a revision this action created is
// undone, and only while it is the latest. A read-only or disconnected cluster
// gets no further writes, and a reloaded page's action is not undone.
func (o *helmOp) undo(session string, conn *cluster.Conn, line func(string, ...any)) helmUndo {
	c := o.c
	before := o.undoFrom.revision
	skip := func(reason, detail string) helmUndo {
		return helmUndo{message: "not rolled back: " + reason, detail: "notRolledBack=" + detail}
	}
	ctx, cancel := context.WithTimeout(c.ctx, o.undoFrom.timeout)
	defer cancel()
	// Registered before the guards are checked: a tag, disconnect or reload
	// after the check cancels it.
	c.recoveryMu.Lock()
	c.recoveries[session] = helmRecovery{cluster: o.cluster, cancel: cancel}
	c.recoveryMu.Unlock()
	defer func() {
		c.recoveryMu.Lock()
		delete(c.recoveries, session)
		c.recoveryMu.Unlock()
	}()

	if c.pageGen() != o.page {
		return skip("the page was reloaded, and the release stays failed", "page-reloaded")
	}

	verb := "helm-rollback"
	if before == 0 {
		verb = "helm-uninstall"
	}
	u := &helmOp{c: c, verb: verb, cluster: o.cluster, namespace: o.namespace, release: o.release}
	gate := helm.NewGate(u.permit(ctx, conn))
	cfg, err := c.helmConfig(conn, o.namespace, gate)
	if err != nil {
		return skip("no connection to the cluster", "disconnected")
	}
	latest, err := helm.Latest(cfg, o.release)
	// A refused upgrade leaves a placeholder after its revision.
	created := before + 1
	if latest.Placeholder {
		created++
	}
	switch {
	case err != nil:
		return skip("the release could not be read", "unreadable")
	case latest.Revision == before:
		return skip("the action did not create a revision", "nothing-started")
	case latest.Revision != created || latest.Action != o.own.Action:
		return skip("the latest revision is not the one this action created", "not-ours")
	case latest.Status != common.StatusFailed.String():
		return skip(fmt.Sprintf("revision %d is %s", latest.Revision, latest.Status), latest.Status)
	case c.tags(o.cluster).ReadOnly:
		return skip("the cluster is read-only, and the release stays failed", "read-only")
	}
	if cur, ok := c.clusters.Get(o.cluster); !ok || cur != conn || c.stopping.Load() {
		return skip("the cluster was disconnected, and the release stays failed", "disconnected")
	}
	own := helm.Own{Uninstall: true}
	target := 0
	if before > 0 {
		target, err = helm.RollbackTarget(cfg, o.release, before)
		if err != nil || target == 0 {
			return skip("there is no successful revision", "no-revision")
		}
		own = helm.Own{Description: helm.RollbackDescription(target, utilrand.String(10))}
		u.detail = "automatic revision=" + strconv.Itoa(target)
		line("rolling back to revision %d", target)
	} else {
		u.detail = "automatic"
		line("uninstalling the failed release")
	}
	u.record("start "+u.detail, nil)
	pin := latest
	var unhold helm.Unhold
	if before == 0 {
		// An uninstall creates no revision: an upgrade of another client
		// could slip in before its first write.
		pin, unhold, err = helm.Reserve(cfg, o.release, latest)
	}
	ran := false
	if err == nil {
		err = u.attempt(cfg, gate, own, func() error {
			ran = true
			// Another client may have taken the release over since it was
			// checked, the start entry's write included.
			helm.Pin(cfg, pin)
			if before == 0 {
				return helm.Uninstall(ctx, cfg, o.release, false, true)
			}
			_, err := helm.Rollback(ctx, cfg, o.release, target, true, own.Description)
			return err
		})
	}
	if unhold != nil {
		// Whatever happened, the placeholder must not stay pending.
		if uerr := unhold(!ran); uerr != nil {
			slog.Error("core: releasing a helm placeholder", "cluster", o.cluster, "release", o.release, "err", uerr)
		}
	}
	switch {
	case errors.Is(err, helm.ErrMoved):
		u.record("failed "+u.detail, apierr.New(apierr.Conflict, "the release changed"))
		return skip("the latest revision is not the one this action created", "not-ours")
	case err != nil && ctx.Err() != nil:
		u.record("cancelled "+u.detail, apierr.New(apierr.Conflict, "cancelled"))
		return helmUndo{message: "undoing it was stopped", detail: "rollbackCancelled"}
	case err != nil:
		err = c.helmError(o.cluster, conn, err)
		u.record("failed "+u.detail, err)
		return helmUndo{message: "undoing it failed: " + apierr.As(err).Message, detail: "rollbackFailed"}
	}
	u.record("completed "+u.detail, nil)
	if before > 0 {
		return helmUndo{message: "rolled back to revision " + strconv.Itoa(target), detail: "rolledBack"}
	}
	return helmUndo{message: "the failed release was uninstalled", detail: "uninstalled"}
}

// needsConfirm reports whether a production cluster still needs the release
// name typed for a change with risks.
func (c *Core) needsConfirm(clusterID, release, confirm string) bool {
	return confirm != release && c.tags(clusterID).Production
}

func chartDetail(chart, version string, revision int) string {
	s := "chart=" + applog.SafeRef(chart) + " version=" + version
	if revision > 0 {
		s += " revision=" + strconv.Itoa(revision)
	}
	return s
}

func released(r HelmRelease) helmResult {
	return helmResult{
		detail:   chartDetail(r.Chart, r.ChartVersion, r.Revision),
		revision: r.Revision,
		message:  fmt.Sprintf("revision %d is %s", r.Revision, r.Status),
	}
}

func recovery(rollbackOnFailure bool, revision, timeoutSeconds int) *helmRecover {
	if !rollbackOnFailure {
		return nil
	}
	if timeoutSeconds <= 0 {
		timeoutSeconds = helm.DefaultTimeoutSeconds
	}
	return &helmRecover{revision: revision, timeout: time.Duration(timeoutSeconds) * time.Second}
}

// HelmInstall installs a chart in a "helm" session and returns its id. On a
// production cluster a plan with risks needs Confirm to equal the release
// name.
func (c *Core) HelmInstall(ctx context.Context, req HelmInstallRequest) (id string, err error) {
	op := &helmOp{c: c, page: c.pageGen(), verb: "helm-install", cluster: req.Cluster, namespace: req.Namespace, release: req.Release,
		detail: chartDetail(req.Chart, req.Version, 0)}
	defer func() { op.refused(err) }()
	conn, cfg, err := op.write(ctx)
	if err != nil {
		return "", err
	}
	archive, latest, err := c.checkedChart(req.Cluster, conn, cfg, req.Release,
		HelmChartRef{Chart: req.Chart, Version: req.Version},
		previewed{digest: req.ChartDigest, revision: req.Revision, deployed: req.RevisionDeployed})
	if err != nil {
		return "", err
	}
	if c.needsConfirm(req.Cluster, req.Release, req.Confirm) {
		p, err := c.installPlan(ctx, conn, cfg, archive, req)
		if err != nil {
			return "", err
		}
		if len(p.Risks) > 0 {
			return "", apierr.New(apierr.Invalid, confirmNameMessage)
		}
	}
	req.Action = utilrand.String(10)
	op.own = helm.Own{Action: req.Action}
	op.undoFrom = recovery(req.RollbackOnFailure, latest.Revision, req.TimeoutSeconds)
	return op.start(conn, func(ctx context.Context, cfg *action.Configuration, line func(string, ...any)) (helmResult, error) {
		ch, err := loadUnchanged(cfg, req.Release, latest, archive)
		if err != nil {
			return helmResult{}, err
		}
		line("installing %s %s as %s/%s", ch.Metadata.Name, ch.Metadata.Version, req.Namespace, req.Release)
		r, err := helm.Install(ctx, cfg, ch, req)
		if err != nil {
			return helmResult{}, err
		}
		return released(r), nil
	})
}

// HelmUpgrade upgrades a release in a "helm" session and returns its id. On a
// production cluster a plan with risks needs Confirm to equal the release
// name.
func (c *Core) HelmUpgrade(ctx context.Context, req HelmUpgradeRequest) (id string, err error) {
	op := &helmOp{c: c, page: c.pageGen(), verb: "helm-upgrade", cluster: req.Cluster, namespace: req.Namespace, release: req.Release,
		detail: chartDetail(req.Chart, req.Version, 0)}
	defer func() { op.refused(err) }()
	conn, cfg, err := op.write(ctx)
	if err != nil {
		return "", err
	}
	archive, latest, err := c.checkedChart(req.Cluster, conn, cfg, req.Release,
		HelmChartRef{Chart: req.Chart, Version: req.Version},
		previewed{digest: req.ChartDigest, revision: req.Revision, deployed: req.RevisionDeployed})
	if err != nil {
		return "", err
	}
	if c.needsConfirm(req.Cluster, req.Release, req.Confirm) {
		p, err := c.upgradePlan(ctx, conn, cfg, archive, req)
		if err != nil {
			return "", err
		}
		if len(p.Risks) > 0 {
			return "", apierr.New(apierr.Invalid, confirmNameMessage)
		}
		if p.Revision != latest.Revision || p.RevisionDeployed != latest.Deployed {
			return "", apierr.New(apierr.Conflict, helmChangedMessage)
		}
	}
	req.Action = utilrand.String(10)
	op.own = helm.Own{Action: req.Action}
	op.undoFrom = recovery(req.RollbackOnFailure, latest.Revision, req.TimeoutSeconds)
	return op.start(conn, func(ctx context.Context, cfg *action.Configuration, line func(string, ...any)) (helmResult, error) {
		ch, err := loadUnchanged(cfg, req.Release, latest, archive)
		if err != nil {
			return helmResult{}, err
		}
		line("upgrading %s/%s to %s %s", req.Namespace, req.Release, ch.Metadata.Name, ch.Metadata.Version)
		r, err := helm.Upgrade(ctx, cfg, ch, req)
		if err != nil {
			return helmResult{}, err
		}
		return released(r), nil
	})
}

// HelmRollback rolls a release back to a revision in a "helm" session and
// returns its id. A production cluster needs Confirm to equal the release
// name.
func (c *Core) HelmRollback(ctx context.Context, clusterID, namespace, name string, revision int, opts ActionOptions) (id string, err error) {
	op := &helmOp{c: c, page: c.pageGen(), verb: "helm-rollback", cluster: clusterID, namespace: namespace, release: name,
		detail: "revision=" + strconv.Itoa(revision)}
	defer func() { op.refused(err) }()
	conn, cfg, err := op.write(ctx)
	if err != nil {
		return "", err
	}
	if c.needsConfirm(clusterID, name, opts.Confirm) {
		return "", apierr.New(apierr.Invalid, confirmNameMessage)
	}
	if revision <= 0 {
		return "", apierr.New(apierr.Invalid, "choose a revision to roll back to")
	}
	target, err := helm.Get(cfg, name, revision)
	if err != nil {
		return "", c.helmError(clusterID, conn, err)
	}
	op.detail = chartDetail(target.Chart, target.ChartVersion, revision)
	op.own = helm.Own{Description: helm.RollbackDescription(revision, utilrand.String(10))}
	return op.start(conn, func(ctx context.Context, cfg *action.Configuration, line func(string, ...any)) (helmResult, error) {
		line("rolling %s/%s back to revision %d", namespace, name, revision)
		r, err := helm.Rollback(ctx, cfg, name, revision, false, op.own.Description)
		if err != nil {
			return helmResult{}, err
		}
		res := released(r)
		res.detail += " rolledBackTo=" + strconv.Itoa(revision)
		return res, nil
	})
}

// HelmUninstall uninstalls a release in a "helm" session and returns its id.
// A production cluster needs Confirm to equal the release name.
func (c *Core) HelmUninstall(ctx context.Context, clusterID, namespace, name string, opts HelmUninstallOptions) (id string, err error) {
	keep := fmt.Sprintf(" keepHistory=%t", opts.KeepHistory)
	op := &helmOp{c: c, page: c.pageGen(), verb: "helm-uninstall", cluster: clusterID, namespace: namespace, release: name,
		detail: strings.TrimSpace(keep)}
	defer func() { op.refused(err) }()
	conn, cfg, err := op.write(ctx)
	if err != nil {
		return "", err
	}
	if c.needsConfirm(clusterID, name, opts.Confirm) {
		return "", apierr.New(apierr.Invalid, confirmNameMessage)
	}
	current, err := helm.Get(cfg, name, 0)
	if err != nil {
		return "", c.helmError(clusterID, conn, err)
	}
	op.detail = chartDetail(current.Chart, current.ChartVersion, current.Revision) + keep
	op.own = helm.Own{Uninstall: true}
	return op.start(conn, func(ctx context.Context, cfg *action.Configuration, line func(string, ...any)) (helmResult, error) {
		line("uninstalling %s/%s", namespace, name)
		if err := helm.Uninstall(ctx, cfg, name, opts.KeepHistory, false); err != nil {
			return helmResult{}, err
		}
		return helmResult{message: "release uninstalled"}, nil
	})
}

// HelmRepos lists the chart repositories.
func (c *Core) HelmRepos(_ context.Context) ([]HelmRepo, error) {
	out, err := c.helmStore.Repos()
	return out, wrap(err)
}

// recordRepo audits a change to the chart repositories.
func (c *Core) recordRepo(verb, name, detail string, err error) {
	c.recordEntry(audit.Entry{Verb: verb, Group: "helm.sh", Resource: "repositories", Name: name, Detail: detail}, err)
}

// HelmAddRepo adds an HTTP(S) chart repository after downloading its index.
func (c *Core) HelmAddRepo(_ context.Context, spec HelmRepoSpec) (err error) {
	defer func() { c.recordRepo("helm-repo-add", spec.Name, "url="+applog.SafeRef(spec.URL), err) }()
	return wrap(c.helmStore.AddRepo(spec))
}

// HelmRemoveRepo removes a chart repository.
func (c *Core) HelmRemoveRepo(_ context.Context, name string) (err error) {
	defer func() { c.recordRepo("helm-repo-remove", name, "", err) }()
	return wrap(c.helmStore.RemoveRepo(name))
}

// HelmUpdateRepos downloads the index of the named repositories, or of all.
func (c *Core) HelmUpdateRepos(_ context.Context, names []string) (err error) {
	defer func() { c.recordRepo("helm-repo-update", strings.Join(names, ","), "", err) }()
	return wrap(c.helmStore.UpdateRepos(names))
}

// HelmSearchCharts searches the cached repository indexes; it never fetches.
func (c *Core) HelmSearchCharts(_ context.Context, query string) ([]HelmChartVersion, error) {
	out, err := c.helmStore.Search(query)
	return out, wrap(err)
}

// HelmChartInfo downloads a chart and returns its README, default values and
// versions.
func (c *Core) HelmChartInfo(_ context.Context, ref HelmChartRef) (HelmChartInfo, error) {
	info, err := c.helmStore.ChartInfo(ref)
	return info, wrap(err)
}
