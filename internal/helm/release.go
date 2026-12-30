package helm

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/chart/common/util"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	chartutil "helm.sh/helm/v4/pkg/chart/v2/util"
	"helm.sh/helm/v4/pkg/kube"
	ri "helm.sh/helm/v4/pkg/release"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"
	"sigs.k8s.io/yaml"

	"github.com/SeptBlast/spar/internal/apierr"
)

// actionLabel marks the revision an install or upgrade of Spar created.
const actionLabel = "spar.dev/action"

// placeholderLabel marks a revision that only holds its number against other
// clients. Its value is that number: the CLI copies labels to later revisions.
const placeholderLabel = "spar.dev/placeholder"

func actionLabels(action string) map[string]string {
	if action == "" {
		return nil
	}
	return map[string]string{actionLabel: action}
}

// maxHistory is how many revisions a release keeps, as the Helm CLI does.
const maxHistory = 10

func asRelease(r ri.Releaser) (*release.Release, error) {
	switch v := r.(type) {
	case *release.Release:
		if v != nil {
			return v, nil
		}
	case release.Release:
		return &v, nil
	}
	return nil, apierr.New(apierr.Internal, "unsupported release type %T", r)
}

func releases(list []ri.Releaser) ([]*release.Release, error) {
	out := make([]*release.Release, 0, len(list))
	for _, r := range list {
		v, err := asRelease(r)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func summary(r *release.Release) Release {
	s := Release{Namespace: r.Namespace, Name: r.Name, Revision: r.Version}
	if r.Info != nil {
		s.Status, s.Updated = r.Info.Status.String(), r.Info.LastDeployed
	}
	if r.Chart != nil && r.Chart.Metadata != nil {
		m := r.Chart.Metadata
		s.Chart, s.ChartVersion, s.AppVersion = m.Name, m.Version, m.AppVersion
	}
	return s
}

// List returns the latest revision of every release cfg's storage sees, by
// namespace and name.
func List(cfg *action.Configuration) ([]Release, error) {
	l := action.NewList(cfg)
	l.AllNamespaces, l.All, l.StateMask = true, true, action.ListAll
	found, err := l.Run()
	if err != nil {
		return nil, err
	}
	all, err := releases(found)
	if err != nil {
		return nil, err
	}
	out := make([]Release, len(all))
	for i, r := range all {
		out[i] = summary(r)
	}
	slices.SortFunc(out, func(a, b Release) int {
		return cmp.Or(strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Name, b.Name))
	})
	return out, nil
}

// revision returns revision n of a release, or its latest when n is 0.
func revision(cfg *action.Configuration, name string, n int) (*release.Release, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	var r ri.Releaser
	var err error
	if n <= 0 {
		r, err = cfg.Releases.Last(name)
	} else {
		r, err = cfg.Releases.Get(name, n)
	}
	if err != nil {
		return nil, err
	}
	return asRelease(r)
}

func validName(name string) error {
	if err := chartutil.ValidateReleaseName(name); err != nil {
		return apierr.New(apierr.Invalid, "invalid release name %q: lower-case letters, digits, '-' and '.', at most 53 characters", name)
	}
	return nil
}

func valuesYAML(v map[string]any) (string, error) {
	if len(v) == 0 {
		return "", nil
	}
	b, err := yaml.Marshal(v)
	if err != nil {
		return "", apierr.New(apierr.Internal, "encode values: %v", err)
	}
	return string(b), nil
}

// Get returns revision n of a release (0: the latest).
func Get(cfg *action.Configuration, name string, n int) (ReleaseDetail, error) {
	r, err := revision(cfg, name, n)
	if err != nil {
		return ReleaseDetail{}, err
	}
	d := ReleaseDetail{Release: summary(r), Manifest: maskManifest(r.Manifest, r.Namespace)}
	if r.Info != nil {
		d.Description, d.Notes = r.Info.Description, r.Info.Notes
	}
	if d.Values, err = valuesYAML(r.Config); err != nil {
		return ReleaseDetail{}, err
	}
	if r.Chart != nil {
		computed, err := util.CoalesceValues(r.Chart, r.Config)
		if err != nil {
			return ReleaseDetail{}, apierr.New(apierr.Internal, "compute values: %v", err)
		}
		if d.ComputedValues, err = valuesYAML(computed); err != nil {
			return ReleaseDetail{}, err
		}
	}
	return d, nil
}

// History returns every stored revision of a release, newest first.
func History(cfg *action.Configuration, name string) ([]Revision, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	found, err := cfg.Releases.History(name)
	if err != nil {
		return nil, err
	}
	all, err := releases(found)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, driver.ErrReleaseNotFound
	}
	out := make([]Revision, len(all))
	for i, r := range all {
		out[i] = Revision{Release: summary(r)}
		if r.Info != nil {
			out[i].Description = r.Info.Description
		}
	}
	slices.SortFunc(out, func(a, b Revision) int { return b.Revision - a.Revision })
	return out, nil
}

// DiffRevisions compares revisions from and to of a release.
func DiffRevisions(cfg *action.Configuration, name string, from, to int) (Diff, error) {
	if from <= 0 || to <= 0 {
		return Diff{}, apierr.New(apierr.Invalid, "revisions must be positive")
	}
	a, err := revision(cfg, name, from)
	if err != nil {
		return Diff{}, err
	}
	b, err := revision(cfg, name, to)
	if err != nil {
		return Diff{}, err
	}
	m := diffManifests(a.Manifest, b.Manifest, a.Namespace, manifestKeeps)
	d := Diff{From: from, To: to, FromManifest: m.current, ToManifest: m.next, Changes: m.changes}
	if d.FromValues, err = valuesYAML(a.Config); err != nil {
		return Diff{}, err
	}
	if d.ToValues, err = valuesYAML(b.Config); err != nil {
		return Diff{}, err
	}
	return d, nil
}

// ParseValues reads the user's values YAML. The parser's message is not
// passed on: it quotes the input.
func ParseValues(s string) (map[string]any, error) {
	v, err := common.ReadValues([]byte(s))
	if err != nil {
		return nil, apierr.New(apierr.Invalid, "values are not a valid YAML mapping")
	}
	return v, nil
}

func timeout(seconds int) time.Duration {
	if seconds <= 0 {
		seconds = DefaultTimeoutSeconds
	}
	return time.Duration(seconds) * time.Second
}

// waiting is how an action waits: for every resource when wait is set, else
// for hooks only (the CLI's default). Cancelling ctx ends the wait.
func waiting(ctx context.Context, wait bool) (kube.WaitStrategy, []kube.WaitOption) {
	strategy := kube.HookOnlyStrategy
	if wait {
		strategy = kube.StatusWatcherStrategy
	}
	return strategy, []kube.WaitOption{kube.WithWaitContext(ctx)}
}

func newInstall(ctx context.Context, cfg *action.Configuration, req InstallRequest) *action.Install {
	in := action.NewInstall(cfg)
	in.ReleaseName, in.Namespace = req.Release, req.Namespace
	in.CreateNamespace = req.CreateNamespace
	in.Labels = actionLabels(req.Action)
	in.Timeout = timeout(req.TimeoutSeconds)
	in.WaitStrategy, in.WaitOptions = waiting(ctx, req.Wait || req.RollbackOnFailure)
	return in
}

func runInstall(ctx context.Context, in *action.Install, c *chart.Chart, values string) (*release.Release, error) {
	if err := validName(in.ReleaseName); err != nil {
		return nil, err
	}
	vals, err := ParseValues(values)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The SDK does not stop its work when its context ends: it only stops
	// waiting for it, and keeps mutating. So it gets one that never ends, and
	// cancellation reaches it through the gated transport and the wait.
	r, err := in.RunWithContext(context.WithoutCancel(ctx), c, vals)
	if err != nil {
		return nil, err
	}
	return asRelease(r)
}

// PreviewInstall renders the install with a server-side dry run. It changes
// nothing.
func PreviewInstall(ctx context.Context, cfg *action.Configuration, c *chart.Chart, req InstallRequest) (Plan, error) {
	// The SDK checks the name only when it installs.
	if err := validName(req.Release); err != nil {
		return Plan{}, err
	}
	if found, err := cfg.Releases.History(req.Release); err == nil && len(found) > 0 {
		return Plan{}, apierr.New(apierr.Conflict, "release %q already exists in namespace %s", req.Release, req.Namespace)
	} else if err != nil && !errors.Is(err, driver.ErrReleaseNotFound) {
		return Plan{}, err
	}
	in := newInstall(ctx, cfg, req)
	in.DryRunStrategy = action.DryRunServer
	r, err := runInstall(ctx, in, c, req.Values)
	if err != nil {
		return Plan{}, err
	}
	return plan(cfg, c, State{}, "", r), nil
}

// Install installs the chart. req.RollbackOnFailure only makes it wait for
// the resources: the caller undoes a failed install.
func Install(ctx context.Context, cfg *action.Configuration, c *chart.Chart, req InstallRequest) (Release, error) {
	r, err := runInstall(ctx, newInstall(ctx, cfg, req), c, req.Values)
	if err != nil {
		return Release{}, err
	}
	return summary(r), nil
}

func newUpgrade(ctx context.Context, cfg *action.Configuration, req UpgradeRequest) *action.Upgrade {
	up := action.NewUpgrade(cfg)
	up.Namespace = req.Namespace
	up.Timeout = timeout(req.TimeoutSeconds)
	up.WaitStrategy, up.WaitOptions = waiting(ctx, req.Wait || req.RollbackOnFailure)
	up.ReuseValues, up.ResetValues = req.ReuseValues, req.ResetValues
	up.MaxHistory = maxHistory
	up.Labels = actionLabels(req.Action)
	return up
}

func runUpgrade(ctx context.Context, up *action.Upgrade, c *chart.Chart, req UpgradeRequest) (*release.Release, error) {
	if err := validName(req.Release); err != nil {
		return nil, err
	}
	if req.ReuseValues && req.ResetValues {
		return nil, apierr.New(apierr.Invalid, "reuse values and reset values exclude each other")
	}
	vals, err := ParseValues(req.Values)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// As in runInstall.
	r, err := up.RunWithContext(context.WithoutCancel(ctx), req.Release, c, vals)
	if err != nil {
		return nil, err
	}
	return asRelease(r)
}

// deployed is the revision an upgrade starts from: the latest if deployed,
// else the deployed one, else the latest.
func deployed(cfg *action.Configuration, name string) (*release.Release, error) {
	last, err := revision(cfg, name, 0)
	if err != nil || (last.Info != nil && last.Info.Status == rcommon.StatusDeployed) {
		return last, err
	}
	r, err := cfg.Releases.Deployed(name)
	if errors.Is(err, driver.ErrNoDeployedReleases) {
		return last, nil
	}
	if err != nil {
		return nil, err
	}
	return asRelease(r)
}

// PreviewUpgrade renders the new revision with a server-side dry run and
// compares it with the current one. It changes nothing.
func PreviewUpgrade(ctx context.Context, cfg *action.Configuration, c *chart.Chart, req UpgradeRequest) (Plan, error) {
	if err := validName(req.Release); err != nil {
		return Plan{}, err
	}
	latest, err := Latest(cfg, req.Release)
	if err != nil {
		return Plan{}, err
	}
	current, err := deployed(cfg, req.Release)
	if err != nil {
		return Plan{}, err
	}
	up := newUpgrade(ctx, cfg, req)
	up.DryRunStrategy = action.DryRunServer
	r, err := runUpgrade(ctx, up, c, req)
	if err != nil {
		return Plan{}, err
	}
	return plan(cfg, c, latest, current.Manifest, r), nil
}

func plan(cfg *action.Configuration, c *chart.Chart, latest State, current string, next *release.Release) Plan {
	m := diffManifests(current, next.Manifest, next.Namespace, liveKeeps(cfg.KubeClient))
	p := Plan{
		Chart: c.Metadata.Name, ChartVersion: c.Metadata.Version,
		Revision: latest.Revision, RevisionDeployed: latest.Deployed,
		Current: m.current, New: m.next, Changes: m.changes, Risks: m.risks,
		Hooks: []Hook{}, CRDs: []string{},
	}
	for _, h := range next.Hooks {
		events := make([]string, len(h.Events))
		for i, e := range h.Events {
			events[i] = e.String()
		}
		p.Hooks = append(p.Hooks, Hook{Kind: h.Kind, Name: h.Name, Events: events})
	}
	if latest.Revision == 0 {
		for _, crd := range c.CRDObjects() {
			for _, o := range parseManifest(string(crd.File.Data), next.Namespace) {
				p.CRDs = append(p.CRDs, o.name)
			}
		}
	}
	return p
}

// State is a release's latest revision. It is zero when there is none.
type State struct {
	Revision int
	Status   string
	// Deployed is when the revision was deployed, which tells it apart from
	// one of the same number after a reinstall.
	Deployed string
	// Action is the Spar action that created it, if one did.
	Action string
	// Placeholder says that it only holds its number; see reserve.
	Placeholder bool
}

// Latest is the state of a release.
func Latest(cfg *action.Configuration, name string) (State, error) {
	r, err := revision(cfg, name, 0)
	if errors.Is(err, driver.ErrReleaseNotFound) {
		return State{}, nil
	}
	if err != nil {
		return State{}, err
	}
	return stateOf(r), nil
}

func stateOf(r *release.Release) State {
	s := State{Revision: r.Version, Action: r.Labels[actionLabel], Placeholder: isPlaceholder(r)}
	if r.Info != nil {
		s.Status, s.Deployed = r.Info.Status.String(), r.Info.LastDeployed.UTC().Format(time.RFC3339Nano)
	}
	return s
}

func isPlaceholder(r *release.Release) bool {
	return r.Labels[placeholderLabel] == strconv.Itoa(r.Version)
}

// reserve takes the revision number after of with Create, which fails when
// another client has it: a client that read the history before cannot create
// its revision any more, and one that reads it now is told that an operation
// is in progress. The placeholder is a copy of of, so that an action reading
// it as the latest revision works on the same objects. It is pending until the
// caller records an outcome. The driver is called directly: Storage.Create
// prunes history.
//
// A Create that fails may still have stored the placeholder (a lost answer);
// it is then marked failed here, so that it does not lock the release.
func reserve(cfg *action.Configuration, of *release.Release, why string) (*release.Release, error) {
	info := *of.Info
	info.Status, info.Description, info.LastDeployed = rcommon.StatusPendingRollback, why, time.Now()
	next := *of
	next.Info, next.Version = &info, of.Version+1
	next.Labels = maps.Clone(of.Labels)
	if next.Labels == nil {
		next.Labels = map[string]string{}
	}
	next.Labels[placeholderLabel] = strconv.Itoa(next.Version)
	key := fmt.Sprintf("%s.%s.v%d", storage.HelmStorageType, next.Name, next.Version)
	err := cfg.Releases.Driver.Create(key, &next)
	if err != nil && !errors.Is(err, driver.ErrReleaseExists) {
		got, gerr := revision(cfg, next.Name, next.Version)
		if gerr == nil && isPlaceholder(got) && got.Info.LastDeployed.Equal(info.LastDeployed) {
			got.SetStatus(rcommon.StatusFailed, why)
			err = errors.Join(err, cfg.Releases.Update(got))
		}
	}
	return &next, err
}

// Unhold gives up a placeholder taken by Reserve: one still pending is marked
// failed, as a pending release refuses upgrades. untouched says that no action
// ran since Reserve: the placeholder is then written without reading it first,
// so that a failing read cannot leave it pending.
type Unhold func(untouched bool) error

// Reserve takes the revision number after want, the latest, so that no other
// client can upgrade the release before the action that follows has written
// anything. It returns the state to Pin that action to, and ErrMoved when the
// release is no longer at want. The caller must call the Unhold once it is done,
// whatever happened.
func Reserve(cfg *action.Configuration, name string, want State) (State, Unhold, error) {
	r, err := revision(cfg, name, 0)
	if errors.Is(err, driver.ErrReleaseNotFound) {
		return State{}, nil, ErrMoved
	}
	if err != nil {
		return State{}, nil, err
	}
	if stateOf(r) != want {
		return State{}, nil, ErrMoved
	}
	const why = "Spar: held this revision number to uninstall the failed release"
	held, err := reserve(cfg, r, "Spar: uninstalling the failed release")
	if errors.Is(err, driver.ErrReleaseExists) {
		return State{}, nil, ErrMoved
	}
	if err != nil {
		return State{}, nil, err
	}
	// The state is taken before anything can change held.
	return stateOf(held), func(untouched bool) error {
		if !untouched {
			current, err := revision(cfg, name, held.Version)
			if errors.Is(err, driver.ErrReleaseNotFound) {
				return nil // purged by the uninstall
			}
			if err != nil {
				return err
			}
			if !current.Info.Status.IsPending() || !isPlaceholder(current) {
				return nil
			}
		}
		held.SetStatus(rcommon.StatusFailed, why)
		return cfg.Releases.Update(held)
	}, nil
}

// Snapshot is a release before an action, for Abandon.
type Snapshot struct {
	revision int
	deployed []int
}

// Before snapshots a release.
func Before(cfg *action.Configuration, name string) (Snapshot, error) {
	found, err := cfg.Releases.History(name)
	if errors.Is(err, driver.ErrReleaseNotFound) {
		return Snapshot{}, nil
	}
	if err != nil {
		return Snapshot{}, err
	}
	all, err := releases(found)
	if err != nil {
		return Snapshot{}, err
	}
	var s Snapshot
	for _, r := range all {
		s.revision = max(s.revision, r.Version)
		if r.Info != nil && r.Info.Status == rcommon.StatusDeployed {
			s.deployed = append(s.deployed, r.Version)
		}
	}
	return s, nil
}

// Own tells which revision is an action's: for an install or upgrade the next
// one, labelled with Action (the CLI copies labels to later revisions); for a
// rollback the one with Description; for an uninstall the latest before.
type Own struct {
	Action      string
	Description string
	Uninstall   bool
}

// RollbackDescription describes the revision a rollback of Spar creates, and
// tells it apart from any other rollback to the same revision.
func RollbackDescription(revision int, action string) string {
	return fmt.Sprintf("Rollback to %d (spar %s)", revision, action)
}

func (o Own) owns(r *release.Release, before Snapshot) bool {
	switch {
	case o.Uninstall:
		return r.Version == before.revision
	case o.Description != "":
		return r.Version > before.revision && r.Info.Description == o.Description
	}
	return r.Version == before.revision+1 && r.Labels[actionLabel] == o.Action
}

// Abandon records what a failed or stopped action left behind, where the SDK
// does not. Only the action's own revision is marked. refused says that the
// gate turned requests away: what the SDK then calls a success is not one.
//
// It returns the revision that now holds the action's release, which is not
// the one the action created when a refused release was moved (see redeploy),
// or 0 when nothing was recorded.
func Abandon(cfg *action.Configuration, name string, before Snapshot, own Own, refused bool, why string) (int, error) {
	found, err := cfg.Releases.History(name)
	if errors.Is(err, driver.ErrReleaseNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	all, err := releases(found)
	if err != nil {
		return 0, err
	}
	var r *release.Release
	for _, x := range all {
		if x.Info != nil && own.owns(x, before) {
			r = x
		}
	}
	if r == nil {
		return 0, nil
	}
	switch status := r.Info.Status; {
	case own.Uninstall:
		// Objects may remain: not uninstalled, and not for ever "uninstalling".
		// An uninstall that wrote nothing leaves its placeholder pending.
		if status != rcommon.StatusUninstalling && (status != rcommon.StatusUninstalled || !refused) &&
			(!status.IsPending() || !isPlaceholder(r)) {
			return 0, nil
		}
	case status.IsPending():
	case status == rcommon.StatusDeployed && refused:
		return redeploy(cfg, name, r, before.deployed, why)
	default:
		return 0, nil
	}
	return r.Version, markFailed(cfg, r, why)
}

// redeploy makes the release that refused revision r replaced the deployed
// one again, as it is still the one to start from.
//
// A placeholder first takes the number after r: a concurrent upgrade that read
// r as deployed can then no longer create its revision, which would leave two
// deployed. The content then moves so that `helm rollback <release>` without a
// revision, which goes to the latest minus one, goes to the release that was
// deployed: r is rewritten as a copy of the replaced revision, deployed, and
// the placeholder, which holds the refused release, is recorded as failed and
// is the latest.
//
// When another client already has the number after r, it has taken over and r
// is only marked failed. A rollback of another client ignores pending
// revisions, so the history is read once more afterwards and it takes the
// release back.
//
// It returns the revision that holds the refused release.
func redeploy(cfg *action.Configuration, name string, r *release.Release, deployed []int, why string) (holds int, err error) {
	// The newest of the replaced revisions that can still be read.
	var replaced []*release.Release
	for _, v := range deployed {
		old, err := revision(cfg, name, v)
		if errors.Is(err, driver.ErrReleaseNotFound) {
			continue // pruned
		}
		if err != nil {
			return r.Version, errors.Join(err, markFailed(cfg, r, why))
		}
		replaced = append(replaced, old)
	}
	if len(replaced) == 0 {
		return r.Version, markFailed(cfg, r, why)
	}
	held, err := reserve(cfg, r, why)
	if errors.Is(err, driver.ErrReleaseExists) {
		return r.Version, markFailed(cfg, r, why)
	}
	if err != nil {
		return r.Version, errors.Join(err, markFailed(cfg, r, why))
	}
	// Released last, whatever happens: a pending release refuses upgrades.
	defer func() {
		err = errors.Join(err, markFailed(cfg, held, why))
	}()
	// Superseded first, so that two revisions are never deployed.
	for _, old := range replaced {
		if old.Info.Status != rcommon.StatusDeployed {
			continue
		}
		old.SetStatus(rcommon.StatusSuperseded, old.Info.Description)
		if err := cfg.Releases.Update(old); err != nil {
			return r.Version, errors.Join(err, markFailed(cfg, r, why))
		}
	}
	from := slices.MaxFunc(replaced, func(a, b *release.Release) int { return a.Version - b.Version })
	info := *from.Info
	info.Status, info.LastDeployed = rcommon.StatusDeployed, time.Now()
	info.Description = fmt.Sprintf("Spar: revision %d restored after a stopped action", from.Version)
	restored := *from
	restored.Info, restored.Version, restored.Labels = &info, r.Version, maps.Clone(from.Labels)
	if err := cfg.Releases.Update(&restored); err != nil {
		return r.Version, errors.Join(err, markFailed(cfg, r, why))
	}
	if latest, err := Latest(cfg, name); err != nil || latest.Revision <= held.Version {
		return held.Version, err
	}
	restored.SetStatus(rcommon.StatusSuperseded, restored.Info.Description)
	return held.Version, cfg.Releases.Update(&restored)
}

func markFailed(cfg *action.Configuration, r *release.Release, why string) error {
	r.SetStatus(rcommon.StatusFailed, why)
	return cfg.Releases.Update(r)
}

// ErrMoved is a release whose latest revision is no longer the expected one.
var ErrMoved = errors.New("the release changed")

// Pin makes the next action of cfg act only while the latest revision of its
// release is want: the history read the SDK acts on fails with
// ErrMoved otherwise. A rollback cannot create a revision another client has
// taken; an uninstall needs Reserve first, as it takes none itself.
func Pin(cfg *action.Configuration, want State) {
	cfg.Releases.Driver = &pinned{Driver: cfg.Releases.Driver, want: want}
}

type pinned struct {
	driver.Driver
	want    State
	checked bool
}

// Query checks the first history read, which is the one an action starts from.
func (p *pinned) Query(labels map[string]string) ([]ri.Releaser, error) {
	found, err := p.Driver.Query(labels)
	if err != nil || p.checked || labels["status"] != "" {
		return found, err
	}
	all, err := releases(found)
	if err != nil {
		return nil, err
	}
	p.checked = true
	if len(all) == 0 || stateOf(slices.MaxFunc(all, func(a, b *release.Release) int { return a.Version - b.Version })) != p.want {
		return nil, ErrMoved
	}
	return found, nil
}

// RollbackTarget is the newest revision before n that was deployed: where a
// failed upgrade goes back to. 0 when there is none.
func RollbackTarget(cfg *action.Configuration, name string, n int) (int, error) {
	history, err := History(cfg, name)
	if err != nil {
		return 0, err
	}
	for _, r := range history {
		if r.Revision <= n && (r.Status == rcommon.StatusDeployed.String() || r.Status == rcommon.StatusSuperseded.String()) {
			return r.Revision, nil
		}
	}
	return 0, nil
}

// Upgrade upgrades the release; see Install about req.RollbackOnFailure.
func Upgrade(ctx context.Context, cfg *action.Configuration, c *chart.Chart, req UpgradeRequest) (Release, error) {
	r, err := runUpgrade(ctx, newUpgrade(ctx, cfg, req), c, req)
	if err != nil {
		return Release{}, err
	}
	return summary(r), nil
}

// Rollback makes revision n of a release current again, as a new revision.
// It waits for hooks only, or for every resource with wait. description, when
// set, replaces the SDK's "Rollback to n".
func Rollback(ctx context.Context, cfg *action.Configuration, name string, n int, wait bool, description string) (Release, error) {
	if n <= 0 {
		return Release{}, apierr.New(apierr.Invalid, "choose a revision to roll back to")
	}
	if _, err := revision(cfg, name, n); err != nil {
		return Release{}, err
	}
	rb := action.NewRollback(cfg)
	rb.Version = n
	rb.Description = description
	rb.Timeout = timeout(0)
	rb.WaitStrategy, rb.WaitOptions = waiting(ctx, wait)
	rb.MaxHistory = maxHistory
	if err := ctx.Err(); err != nil {
		return Release{}, err
	}
	if err := rb.Run(name); err != nil {
		return Release{}, err
	}
	r, err := revision(cfg, name, 0)
	if err != nil {
		return Release{}, err
	}
	return summary(r), nil
}

// Uninstall removes a release's objects, and its history unless keepHistory.
func Uninstall(ctx context.Context, cfg *action.Configuration, name string, keepHistory, wait bool) error {
	if err := validName(name); err != nil {
		return err
	}
	un := action.NewUninstall(cfg)
	un.KeepHistory = keepHistory
	un.Timeout = timeout(0)
	un.WaitStrategy, un.WaitOptions = waiting(ctx, wait)
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := un.Run(name)
	return err
}
