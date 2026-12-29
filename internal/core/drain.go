package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	utilerrors "k8s.io/apimachinery/pkg/util/errors"
	"k8s.io/client-go/kubernetes"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	policyv1client "k8s.io/client-go/kubernetes/typed/policy/v1"
	"k8s.io/kubectl/pkg/drain"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/stream"
)

const (
	defaultDrainTimeout = 5 * time.Minute
	// drainRetryDelay is the wait before retrying an eviction a disruption
	// budget refused, as kubectl uses.
	drainRetryDelay = 5 * time.Second
	// drainReportInterval is how often pods still terminating are reported.
	drainReportInterval = 10 * time.Second
	drainListChunk      = 500
	// drainTimeoutPrefix starts the timeout message, which holds only a
	// duration and so is safe to audit.
	drainTimeoutPrefix = "drain timed out after "
)

// DrainOptions tunes a drain, like the flags of kubectl drain.
type DrainOptions struct {
	IgnoreDaemonSets   bool `json:"ignoreDaemonSets"`
	DeleteEmptyDirData bool `json:"deleteEmptyDirData"`
	Force              bool `json:"force"`
	DisableEviction    bool `json:"disableEviction"`
	// GracePeriodSeconds overrides each pod's grace period, as kubectl's
	// --grace-period does: negative keeps the pod's own, 0 kills at once.
	GracePeriodSeconds int `json:"gracePeriodSeconds"`
	// TimeoutSeconds bounds the drain. 0 means the default of 5 minutes, not
	// "no limit" as in kubectl; a negative value is invalid.
	TimeoutSeconds int `json:"timeoutSeconds"`
	// Confirm must equal the node name on a production cluster.
	Confirm string `json:"confirm"`
}

// DrainPlan is what a drain would do. Retryable Blocked pods are retried until
// the timeout. The others make the drain fail: those without a PDB before
// anything is evicted, those with one when their eviction is refused.
type DrainPlan struct {
	Evict    []DrainPod `json:"evict"`
	Blocked  []DrainPod `json:"blocked"`
	Warnings []string   `json:"warnings"`
}

// DrainPod is one pod of a DrainPlan. PDB names the disruption budget that
// blocks it, if any. Retryable is true for a Blocked pod that only has to wait
// for its budget.
type DrainPod struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Owner     string `json:"owner"`
	Reason    string `json:"reason"`
	PDB       string `json:"pdb"`
	Retryable bool   `json:"retryable"`
}

func (o DrainOptions) timeout() time.Duration {
	if o.TimeoutSeconds <= 0 {
		return defaultDrainTimeout
	}
	return time.Duration(o.TimeoutSeconds) * time.Second
}

func (o DrainOptions) detail() string {
	return fmt.Sprintf("ignoreDaemonSets=%t deleteEmptyDirData=%t force=%t disableEviction=%t gracePeriodSeconds=%d timeout=%s",
		o.IgnoreDaemonSets, o.DeleteEmptyDirData, o.Force, o.DisableEviction, o.GracePeriodSeconds, o.timeout())
}

func (o DrainOptions) helper(ctx context.Context, kube kubernetes.Interface) *drain.Helper {
	return &drain.Helper{
		Ctx:                 ctx,
		Client:              kube,
		Force:               o.Force,
		IgnoreAllDaemonSets: o.IgnoreDaemonSets,
		DeleteEmptyDirData:  o.DeleteEmptyDirData,
		DisableEviction:     o.DisableEviction,
		GracePeriodSeconds:  o.GracePeriodSeconds,
		Timeout:             o.timeout(),
		ChunkSize:           drainListChunk,
		Out:                 io.Discard,
		ErrOut:              io.Discard,
	}
}

// DrainPreview reports the pods a drain of the node would evict and those
// that would block it. It changes nothing.
func (c *Core) DrainPreview(ctx context.Context, ref stream.ObjectRef, opts DrainOptions) (DrainPlan, error) {
	conn, err := c.conn(ctx, ref.Cluster)
	if err != nil {
		return DrainPlan{}, err
	}
	if err := requireResource(ref, "", "nodes"); err != nil {
		return DrainPlan{}, err
	}
	plan, err := drainPlan(ctx, conn.Kube, ref.Name, opts)
	if err != nil {
		return DrainPlan{}, c.apiError(ref.Cluster, conn, err)
	}
	return plan, nil
}

func drainPlan(ctx context.Context, kube kubernetes.Interface, node string, opts DrainOptions) (DrainPlan, error) {
	plan := DrainPlan{Evict: []DrainPod{}, Blocked: []DrainPod{}, Warnings: []string{}}
	if _, err := kube.CoreV1().Nodes().Get(ctx, node, metav1.GetOptions{}); err != nil {
		return plan, err
	}
	list, errs := opts.helper(ctx, kube).GetPodsForDeletion(node)
	if list == nil {
		return plan, errs[0] // the listing failed
	}
	if w := list.Warnings(); w != "" {
		plan.Warnings = strings.Split(w, "; ")
		slices.Sort(plan.Warnings)
	}
	// The helper keeps why a pod cannot be deleted only in its errors, as
	// "cannot delete <reason>: ns/pod, ns/pod".
	blocked := map[string]string{}
	for _, e := range errs {
		msg := strings.TrimPrefix(e.Error(), "cannot delete ")
		i := strings.LastIndex(msg, ": ")
		if i < 0 {
			return plan, e
		}
		for _, pod := range strings.Split(msg[i+2:], ", ") {
			blocked[pod] = msg[:i]
		}
	}
	all, err := kube.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{FieldSelector: "spec.nodeName=" + node})
	if err != nil {
		return plan, err
	}
	evict := map[string]bool{}
	for _, p := range list.Pods() {
		evict[p.Namespace+"/"+p.Name] = true
	}
	budgets := budgetLookup{
		ctx: ctx, kube: kube,
		byNamespace: map[string][]policyv1.PodDisruptionBudget{},
		used:        map[string]int32{},
		warn:        func(w string) { plan.Warnings = append(plan.Warnings, w) },
	}
	for i := range all.Items {
		p := &all.Items[i]
		key := p.Namespace + "/" + p.Name
		dp := DrainPod{Namespace: p.Namespace, Name: p.Name}
		if ref := metav1.GetControllerOf(p); ref != nil {
			dp.Owner = ref.Kind + "/" + ref.Name
		}
		if reason, ok := blocked[key]; ok {
			dp.Reason = reason
			plan.Blocked = append(plan.Blocked, dp)
			continue
		}
		if !evict[key] {
			continue
		}
		if !opts.DisableEviction {
			dp.PDB, dp.Reason, dp.Retryable, err = budgets.blocking(p)
			if err != nil {
				return plan, err
			}
		}
		if dp.PDB != "" {
			plan.Blocked = append(plan.Blocked, dp)
		} else {
			plan.Evict = append(plan.Evict, dp)
		}
	}
	return plan, nil
}

type budgetLookup struct {
	ctx         context.Context
	kube        kubernetes.Interface
	byNamespace map[string][]policyv1.PodDisruptionBudget
	// used counts the disruptions the plan already takes from each budget.
	used map[string]int32
	warn func(string)
}

func (l budgetLookup) list(namespace string) ([]policyv1.PodDisruptionBudget, error) {
	if pdbs, ok := l.byNamespace[namespace]; ok {
		return pdbs, nil
	}
	list, err := l.kube.PolicyV1().PodDisruptionBudgets(namespace).List(l.ctx, metav1.ListOptions{})
	switch {
	case apierrors.IsForbidden(err):
		// Draining needs no access to budgets; only the preview is poorer.
		l.warn("not allowed to list PodDisruptionBudgets in namespace " + namespace + "; evictions there may be refused")
		l.byNamespace[namespace] = nil
		return nil, nil
	case err != nil:
		return nil, err
	}
	l.byNamespace[namespace] = list.Items
	return list.Items, nil
}

// blocking returns the disruption budget that would refuse p's eviction, why,
// and whether waiting can help, following the eviction API's rules. A pod it
// lets through counts against its budget's allowance.
func (l budgetLookup) blocking(p *corev1.Pod) (name, reason string, retryable bool, err error) {
	// The API server evicts these without looking at budgets.
	if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed ||
		p.Status.Phase == corev1.PodPending || p.DeletionTimestamp != nil {
		return "", "", false, nil
	}
	pdbs, err := l.list(p.Namespace)
	if err != nil {
		return "", "", false, err
	}
	var matched []*policyv1.PodDisruptionBudget
	for i := range pdbs {
		sel, err := metav1.LabelSelectorAsSelector(pdbs[i].Spec.Selector)
		if err == nil && sel.Matches(labels.Set(p.Labels)) {
			matched = append(matched, &pdbs[i])
		}
	}
	if len(matched) == 0 {
		return "", "", false, nil
	}
	if len(matched) > 1 {
		return matched[0].Name, "more than one PodDisruptionBudget matches, so eviction fails", false, nil
	}
	b := matched[0]
	if evictsUnhealthy(p, b) {
		return "", "", false, nil
	}
	key := b.Namespace + "/" + b.Name
	allowed := b.Status.DisruptionsAllowed
	if l.used[key] < allowed {
		l.used[key]++
		return "", "", false, nil
	}
	if allowed > 0 {
		return b.Name, fmt.Sprintf("PodDisruptionBudget %s allows %d disruption(s) at a time", b.Name, allowed), true, nil
	}
	return b.Name, fmt.Sprintf("PodDisruptionBudget %s allows no disruptions", b.Name), true, nil
}

// evictsUnhealthy reports whether b lets p be evicted because it is not ready.
func evictsUnhealthy(p *corev1.Pod, b *policyv1.PodDisruptionBudget) bool {
	ready := slices.ContainsFunc(p.Status.Conditions, func(c corev1.PodCondition) bool {
		return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
	})
	if ready {
		return false
	}
	if policy := b.Spec.UnhealthyPodEvictionPolicy; policy != nil && *policy == policyv1.AlwaysAllow {
		return true
	}
	return b.Status.CurrentHealthy >= b.Status.DesiredHealthy && b.Status.DesiredHealthy > 0
}

// Drain cordons the node and evicts its pods in a "drain" session, whose
// progress arrives as session-data lines. It returns the session id. Closing
// the session stops the drain; the node stays cordoned. A production cluster
// needs Confirm to equal the node name. The start and the outcome are both
// audited.
func (c *Core) Drain(ctx context.Context, ref stream.ObjectRef, opts DrainOptions) (id string, err error) {
	// The session is reserved before the node is cordoned and waits here to
	// be told whether to go on.
	ready := make(chan bool, 1)
	defer func() {
		c.recordAction("drain", ref, "start "+opts.detail(), err)
		ready <- err == nil
	}()
	conn, err := c.writeConn(ctx, ref.Cluster)
	if err != nil {
		return "", err
	}
	if err := requireResource(ref, "", "nodes"); err != nil {
		return "", err
	}
	if opts.TimeoutSeconds < 0 {
		return "", apierr.New(apierr.Invalid, "timeout must not be negative")
	}
	if c.tags(ref.Cluster).Production && opts.Confirm != ref.Name {
		return "", apierr.New(apierr.Invalid, confirmNameMessage)
	}
	id, err = c.sessions.Start(c.ctx, ref.Cluster, "drain", func(sctx context.Context, s *ops.Session) error {
		if !<-ready {
			return nil
		}
		err := c.runDrain(sctx, conn, ref, opts, s.ID)
		c.recordDrainOutcome(ref, opts, err)
		return err
	})
	if err != nil {
		return "", wrap(err)
	}
	if err := c.cordon(ctx, conn, ref, true); err != nil {
		return "", err
	}
	// As in OpenExec: a concurrent read-only tag either is seen here or finds
	// the session to close.
	if c.tags(ref.Cluster).ReadOnly {
		_ = c.sessions.Close(id)
		return "", apierr.New(apierr.Forbidden, "%s; node %s remains cordoned", readOnlyMessage, ref.Name)
	}
	if _, err := c.keepSession(id, ref.Cluster, conn); err != nil {
		ae := apierr.As(err)
		return "", apierr.New(ae.Code, "%s; node %s remains cordoned", ae.Message, ref.Name)
	}
	return id, nil
}

func (c *Core) recordDrainOutcome(ref stream.ObjectRef, opts DrainOptions, err error) {
	outcome := "completed"
	switch {
	case errors.Is(err, context.Canceled):
		outcome, err = "cancelled", apierr.New(apierr.Conflict, "drain cancelled")
	case err != nil:
		outcome = "failed"
	}
	c.recordAction("drain", ref, outcome+" "+opts.detail(), err)
}

func (c *Core) runDrain(ctx context.Context, conn *cluster.Conn, ref stream.ObjectRef, opts DrainOptions, session string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	line := func(format string, args ...any) {
		c.emit(event.Event{Type: "session-data", SessionID: session, Lines: []string{fmt.Sprintf(format, args...)}})
	}
	helper := opts.helper(ctx, conn.Kube)
	helper.EvictErrorRetryDelay = c.drainRetryDelay

	line("cordoned %s", ref.Name)
	list, errs := helper.GetPodsForDeletion(ref.Name)
	if list == nil {
		return c.sessionError(ctx, ref.Cluster, conn, apierr.FromK8s(errs[0]))
	}
	if len(errs) > 0 {
		return apierr.New(apierr.Invalid, "cannot drain %s: %v", ref.Name, utilerrors.NewAggregate(errs))
	}
	if w := list.Warnings(); w != "" {
		line("warning: %s", w)
	}

	progress := &drainProgress{line: line, attempts: map[string]int{}}
	helper.Client = watchedKube{Interface: conn.Kube, progress: progress}
	helper.OnPodDeletionOrEvictionStarted = progress.started
	helper.OnPodDeletionOrEvictionFinished = progress.finished
	stop := progress.report(ctx, drainReportInterval)
	start := time.Now()
	err := helper.DeleteOrEvictPods(list.Pods())
	stop()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		// The helper formats most errors into text; the typed cause was
		// kept as it happened.
		if cause := progress.cause(); cause != nil {
			return apierr.New(c.apiError(ref.Cluster, conn, cause).Code, "%v", err)
		}
		if time.Since(start) >= opts.timeout() {
			return apierr.New(apierr.Invalid, "%s%ds; node remains cordoned", drainTimeoutPrefix, int(opts.timeout().Seconds()))
		}
		return c.sessionError(ctx, ref.Cluster, conn, apierr.FromK8s(err))
	}
	line("drained")
	return nil
}

// drainProgress turns the helper's callbacks and requests, which run
// concurrently, into progress lines.
type drainProgress struct {
	line func(format string, args ...any)

	mu sync.Mutex
	// attempts counts the eviction requests of each pod still being drained.
	attempts map[string]int
	// failure is the API error that failed the drain, a 401 if there was one.
	failure error
}

func (p *drainProgress) started(pod *corev1.Pod, _ bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := pod.Namespace + "/" + pod.Name
	p.attempts[key]++
	switch p.attempts[key] {
	case 1:
		p.line("evicting %s", key)
	case 2: // the first request was refused, usually by a disruption budget
		p.line("waiting for %s", key)
	}
}

func (p *drainProgress) finished(pod *corev1.Pod, _ bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := pod.Namespace + "/" + pod.Name
	delete(p.attempts, key)
	if err == nil {
		p.line("evicted %s", key)
	}
}

// refused handles the failure of an eviction or delete request that the helper
// does not retry. It reports no finish for those.
func (p *drainProgress) refused(key string, evicting bool, err error) {
	if err == nil || apierrors.IsTooManyRequests(err) || apierrors.HasStatusCause(err, corev1.NamespaceTerminatingCause) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if apierrors.IsNotFound(err) {
		// After a delete the helper still reports the pod as gone itself.
		if evicting {
			delete(p.attempts, key)
			p.line("evicted %s", key)
		}
		return
	}
	delete(p.attempts, key)
	p.keep(err)
	p.line("error evicting %s: %v", key, err)
}

// keep records err as the cause of a failure; p.mu is held.
func (p *drainProgress) keep(err error) {
	if p.failure == nil || apierrors.IsUnauthorized(err) {
		p.failure = err
	}
}

func (p *drainProgress) cause() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.failure
}

// report repeats "waiting for" for the pods still there every interval, until
// the returned func is called.
func (p *drainProgress) report(ctx context.Context, interval time.Duration) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				p.mu.Lock()
				for key := range p.attempts {
					p.line("waiting for %s", key)
				}
				p.mu.Unlock()
			}
		}
	})
	return func() {
		cancel()
		wg.Wait()
	}
}

// watchedKube is the drain helper's client: it shows progress the errors of
// the helper's requests while they are still typed.
type watchedKube struct {
	kubernetes.Interface
	progress *drainProgress
}

func (k watchedKube) PolicyV1() policyv1client.PolicyV1Interface {
	return watchedPolicy{PolicyV1Interface: k.Interface.PolicyV1(), progress: k.progress}
}

func (k watchedKube) CoreV1() corev1client.CoreV1Interface {
	return watchedCore{CoreV1Interface: k.Interface.CoreV1(), progress: k.progress}
}

type watchedPolicy struct {
	policyv1client.PolicyV1Interface
	progress *drainProgress
}

func (w watchedPolicy) Evictions(namespace string) policyv1client.EvictionInterface {
	return watchedEvictions{EvictionInterface: w.PolicyV1Interface.Evictions(namespace), progress: w.progress}
}

type watchedEvictions struct {
	policyv1client.EvictionInterface
	progress *drainProgress
}

func (w watchedEvictions) Evict(ctx context.Context, eviction *policyv1.Eviction) error {
	err := w.EvictionInterface.Evict(ctx, eviction)
	w.progress.refused(eviction.Namespace+"/"+eviction.Name, true, err)
	return err
}

type watchedCore struct {
	corev1client.CoreV1Interface
	progress *drainProgress
}

func (w watchedCore) Pods(namespace string) corev1client.PodInterface {
	return watchedPods{PodInterface: w.CoreV1Interface.Pods(namespace), namespace: namespace, progress: w.progress}
}

type watchedPods struct {
	corev1client.PodInterface
	namespace string
	progress  *drainProgress
}

func (w watchedPods) Delete(ctx context.Context, name string, opts metav1.DeleteOptions) error {
	err := w.PodInterface.Delete(ctx, name, opts)
	w.progress.refused(w.namespace+"/"+name, false, err)
	return err
}

// Get polls for termination; only a lost permission or credential is kept.
func (w watchedPods) Get(ctx context.Context, name string, opts metav1.GetOptions) (*corev1.Pod, error) {
	pod, err := w.PodInterface.Get(ctx, name, opts)
	if apierrors.IsUnauthorized(err) || apierrors.IsForbidden(err) {
		w.progress.mu.Lock()
		w.progress.keep(err)
		w.progress.mu.Unlock()
	}
	return pod, err
}
