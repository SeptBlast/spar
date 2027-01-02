package core

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"github.com/SeptBlast/spar/internal/ai"
	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

const (
	aiLogTail  = int64(200)
	maxOwners  = 5
	maxRelated = 20
	maxListed  = 500
	// maxListPages bounds the pages of maxListed read of one list.
	maxListPages = 5
	// maxWorkloadPods bounds the pods of a workload that are read.
	maxWorkloadPods = 3
)

var (
	pvsGVR            = resources.GVR{Version: "v1", Resource: "persistentvolumes"}
	servicesGVR       = resources.GVR{Version: "v1", Resource: "services"}
	endpointSlicesGVR = resources.GVR{Group: "discovery.k8s.io", Version: "v1", Resource: "endpointslices"}
	hpasGVR           = resources.GVR{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"}
	pdbsGVR           = resources.GVR{Group: "policy", Version: "v1", Resource: "poddisruptionbudgets"}
	netpolsGVR        = resources.GVR{Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"}
)

// gatherer reads the evidence about one object. Only the object itself is
// required: a read the user's RBAC refuses leaves its part out.
type gatherer struct {
	c    *Core
	ctx  context.Context
	conn *cluster.Conn
	ref  stream.ObjectRef
	ev   ai.Evidence
	logs []*lazyLog
	// logTimedOut has the nodes of which a log read has run out of time.
	logTimedOut map[string]bool
	// fatal is a rejected credential or the end of ctx.
	fatal error
}

// stopped reports that nothing more is to be read.
func (g *gatherer) stopped() bool {
	if g.fatal == nil && g.ctx.Err() != nil {
		g.fatal = wrap(g.ctx.Err())
	}
	return g.fatal != nil
}

// skipped notes the failure of an optional read and reports whether there
// was one.
func (g *gatherer) skipped(err error) bool {
	switch {
	case err == nil:
		return false
	case g.ctx.Err() != nil:
		g.fatal = wrap(g.ctx.Err())
	case authFailure(err, g.conn.ExecAuth):
		g.fatal = g.c.apiError(g.ref.Cluster, g.conn, err)
	}
	return true
}

// aiEvidence reads what Diagnose sends about ref, and its kind. The logs are
// opened only when read; done closes them and returns the rejected credential
// or the end of ctx that reading met.
func (c *Core) aiEvidence(ctx context.Context, conn *cluster.Conn, ref stream.ObjectRef) (ai.Evidence, string, func() error, error) {
	g := &gatherer{c: c, ctx: ctx, conn: conn, ref: ref, logTimedOut: map[string]bool{}}
	done := func() error {
		for _, l := range g.logs {
			l.close()
		}
		return g.fatal
	}
	obj, err := resourceFor(conn.Dynamic, ref).Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		return ai.Evidence{}, "", done, c.apiError(ref.Cluster, conn, err)
	}
	kind := obj.GetKind()
	g.ev.Status, g.ev.Spec = obj, obj
	g.events(obj.GetUID(), kind, ref.Namespace, ref.Name)
	owners := g.owners(obj)
	pods := g.workloadPods(obj)
	for _, p := range pods {
		g.events(p.UID, "Pod", p.Namespace, p.Name)
	}
	sort.SliceStable(g.ev.Events, func(i, j int) bool { return g.ev.Events[i].LastSeen.After(g.ev.Events[j].LastSeen) })
	if ref.GVR.Group == "" && ref.GVR.Resource == "pods" {
		var pod corev1.Pod
		if runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &pod) == nil {
			g.podLogs(&pod, "")
		}
	}
	for _, p := range pods {
		g.podLogs(p, p.Name)
	}
	g.related(obj, owners)
	if g.stopped() {
		return ai.Evidence{}, "", done, g.fatal
	}
	return g.ev, kind, done, nil
}

func (g *gatherer) events(uid types.UID, kind, namespace, name string) {
	if g.stopped() {
		return
	}
	sel := fields.OneTermEqualSelector("involvedObject.uid", string(uid)).String()
	list, err := g.conn.Kube.CoreV1().Events(namespace).List(g.ctx, metav1.ListOptions{FieldSelector: sel})
	if g.skipped(err) {
		return
	}
	object := kind + " " + name
	if namespace != "" {
		object = kind + " " + namespace + "/" + name
	}
	lines := make([]ai.EventLine, 0, len(list.Items))
	for i := range list.Items {
		e := eventItem(&list.Items[i])
		lines = append(lines, ai.EventLine{Object: object, Type: e.Type, Reason: e.Reason, Message: e.Message, Count: e.Count, LastSeen: e.LastSeen})
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].LastSeen.After(lines[j].LastSeen) })
	g.ev.Events = append(g.ev.Events, lines[:min(len(lines), maxEvents)]...)
}

func controllerOf(refs []metav1.OwnerReference) *metav1.OwnerReference {
	for i := range refs {
		if refs[i].Controller != nil && *refs[i].Controller {
			return &refs[i]
		}
	}
	if len(refs) > 0 {
		return &refs[0]
	}
	return nil
}

// owners adds the events of obj's owner chain and returns it.
func (g *gatherer) owners(obj *unstructured.Unstructured) []metav1.OwnerReference {
	var out []metav1.OwnerReference
	owner := controllerOf(obj.GetOwnerReferences())
	for owner != nil && len(out) < maxOwners && !g.stopped() {
		out = append(out, *owner)
		g.events(owner.UID, owner.Kind, g.ref.Namespace, owner.Name)
		ts, err := g.c.typesFor(g.ctx, g.ref.Cluster)
		if g.skipped(err) {
			break
		}
		rt, ok := typeOfKind(ts, owner.APIVersion, owner.Kind)
		if !ok {
			break
		}
		// Metadata only: the owner's own owner is all that is needed.
		r := g.conn.Metadata.Resource(rt.GVR.ToSchema())
		var meta metav1.Object
		if rt.Namespaced {
			meta, err = r.Namespace(g.ref.Namespace).Get(g.ctx, owner.Name, metav1.GetOptions{})
		} else {
			meta, err = r.Get(g.ctx, owner.Name, metav1.GetOptions{})
		}
		if g.skipped(err) {
			break
		}
		owner = controllerOf(meta.GetOwnerReferences())
	}
	return out
}

// lazyLog opens a container's log on its first Read: the context builder may
// have no room for it. Opening and reading it have their own deadline.
type lazyLog struct {
	g      *gatherer
	req    ops.LogsRequest
	node   string
	ctx    context.Context
	cancel context.CancelFunc
	rc     io.ReadCloser
	// note replaces a log of which nothing could be read.
	note io.Reader
	read bool
}

func (l *lazyLog) Read(p []byte) (int, error) {
	if l.note != nil {
		return l.note.Read(p)
	}
	if l.rc == nil {
		// One kubelet serves all pods of a node: after a timeout its other
		// logs are not waited for.
		if l.g.logTimedOut[l.node] {
			return l.unavailable(p, "timed out")
		}
		l.ctx, l.cancel = context.WithTimeout(l.g.ctx, l.g.c.aiLogTimeout)
		rc, err := ops.OpenLogReader(l.ctx, l.g.conn.Kube, l.req)
		if err != nil {
			return l.unavailable(p, l.failed(err))
		}
		l.rc = rc
	}
	n, err := l.rc.Read(p)
	l.read = l.read || n > 0
	if err != nil && err != io.EOF {
		reason := l.failed(err)
		// What arrived stays, marked cut by the reader of this error.
		if !l.read {
			return l.unavailable(p, reason)
		}
	}
	return n, err
}

// failed notes the failed read and returns its reason.
func (l *lazyLog) failed(err error) string {
	timedOut := l.ctx.Err() == context.DeadlineExceeded && l.g.ctx.Err() == nil
	l.g.skipped(err)
	if timedOut {
		l.g.logTimedOut[l.node] = true
		return "timed out"
	}
	return string(apierr.FromK8s(err).Code)
}

// unavailable says so in the log's place: an empty log reads as a silent
// container.
func (l *lazyLog) unavailable(p []byte, reason string) (int, error) {
	l.note = strings.NewReader(fmt.Sprintf("[logs unavailable: %s]\n", reason))
	return l.note.Read(p)
}

func (l *lazyLog) close() {
	if l.rc != nil {
		_ = l.rc.Close() // only read
	}
	if l.cancel != nil {
		l.cancel()
	}
}

// workloadPods picks at most maxWorkloadPods of the pods of the workload obj,
// unhealthy first, and adds their status. Of other objects it has none.
func (g *gatherer) workloadPods(obj *unstructured.Unstructured) []*corev1.Pod {
	switch g.ref.GVR.Group + "/" + g.ref.GVR.Resource {
	case "apps/deployments", "apps/statefulsets", "apps/daemonsets", "apps/replicasets", "batch/jobs":
	default:
		return nil
	}
	sel, ok := selectorAt(obj.Object, "spec", "selector")
	if !ok {
		return nil
	}
	// The selector may also match pods that are not the workload's.
	owners := map[types.UID]bool{obj.GetUID(): true}
	if g.ref.GVR.Resource == "deployments" {
		owners = map[types.UID]bool{}
		for _, rs := range g.list(replicaSetsGVR, sel.String()) {
			if metav1.IsControlledBy(&rs, obj) {
				owners[rs.GetUID()] = true
			}
		}
	}
	type candidate struct {
		obj *unstructured.Unstructured
		pod *corev1.Pod
	}
	var found []candidate
	for _, u := range g.list(podsGVR, sel.String()) {
		owner := metav1.GetControllerOfNoCopy(&u)
		if owner == nil || !owners[owner.UID] {
			continue
		}
		var pod corev1.Pod
		if runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &pod) == nil {
			found = append(found, candidate{&u, &pod})
		}
	}
	slices.SortFunc(found, func(a, b candidate) int {
		ah, ar := podHealth(a.pod)
		bh, br := podHealth(b.pod)
		return cmp.Or(cmp.Compare(ah, bh), cmp.Compare(br, ar), strings.Compare(a.pod.Name, b.pod.Name))
	})
	var out []*corev1.Pod
	for _, c := range found[:min(len(found), maxWorkloadPods)] {
		g.ev.Pods = append(g.ev.Pods, c.obj)
		out = append(out, c.pod)
	}
	return out
}

// podHealth ranks an unhealthy pod 0 and any other 1, and counts its restarts.
func podHealth(p *corev1.Pod) (rank int, restarts int32) {
	bad := !slices.ContainsFunc(p.Status.Conditions, func(c corev1.PodCondition) bool {
		return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
	})
	for _, s := range slices.Concat(p.Status.InitContainerStatuses, p.Status.ContainerStatuses) {
		restarts += s.RestartCount
		w, t := s.State.Waiting, s.State.Terminated
		bad = bad || w != nil && w.Reason != "" || t != nil && t.ExitCode != 0
	}
	// A pod that ran to completion is not ready, and not at fault.
	if p.Status.Phase != corev1.PodSucceeded && (bad || restarts > 0) {
		return 0, restarts
	}
	return 1, restarts
}

// podLogs adds the log of every container of pod that has run, and the one
// before its last restart. label names the pod where the object is not it.
func (g *gatherer) podLogs(pod *corev1.Pod, label string) {
	add := func(container string, previous bool) {
		tail := aiLogTail
		l := &lazyLog{g: g, node: pod.Spec.NodeName, req: ops.LogsRequest{
			Namespace: g.ref.Namespace, Pod: pod.Name, Container: container, Previous: previous, TailLines: &tail,
		}}
		g.logs = append(g.logs, l)
		g.ev.Logs = append(g.ev.Logs, ai.ContainerLogs{Pod: label, Container: container, Previous: previous, Log: l})
	}
	for _, s := range slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses, pod.Status.EphemeralContainerStatuses) {
		if s.State.Running == nil && s.State.Terminated == nil && s.RestartCount == 0 {
			continue // it never started: there is no log
		}
		add(s.Name, false)
		if s.RestartCount > 0 {
			add(s.Name, true)
		}
	}
}

func (g *gatherer) add(obj *unstructured.Unstructured) {
	switch {
	case obj == nil:
	case len(g.ev.Related) < maxRelated:
		g.ev.Related = append(g.ev.Related, obj)
	default:
		g.ev.RelatedTruncated = true
	}
}

func (g *gatherer) get(gvr resources.GVR, namespace, name string) *unstructured.Unstructured {
	if name == "" || g.stopped() {
		return nil
	}
	ref := stream.ObjectRef{GVR: gvr, Namespace: namespace, Name: name}
	obj, err := resourceFor(g.conn.Dynamic, ref).Get(g.ctx, name, metav1.GetOptions{})
	if g.skipped(err) {
		return nil
	}
	return obj
}

// list reads up to maxListPages pages of a list, and says so when there are
// more.
func (g *gatherer) list(gvr resources.GVR, selector string) []unstructured.Unstructured {
	var out []unstructured.Unstructured
	opts := metav1.ListOptions{LabelSelector: selector, Limit: maxListed}
	for page := 1; !g.stopped(); page++ {
		list, err := g.conn.Dynamic.Resource(gvr.ToSchema()).Namespace(g.ref.Namespace).List(g.ctx, opts)
		if g.skipped(err) {
			g.ev.RelatedTruncated = g.ev.RelatedTruncated || page > 1
			break
		}
		out = append(out, list.Items...)
		if opts.Continue = list.GetContinue(); opts.Continue == "" {
			break
		}
		if page == maxListPages {
			g.ev.RelatedTruncated = true
			break
		}
	}
	return out
}

// selectorAt is the label selector at path of obj, if it has a valid one.
func selectorAt(obj map[string]any, path ...string) (labels.Selector, bool) {
	m, ok, _ := unstructured.NestedMap(obj, path...)
	if !ok {
		return nil, false
	}
	var ls metav1.LabelSelector
	if runtime.DefaultUnstructuredConverter.FromUnstructured(m, &ls) != nil {
		return nil, false
	}
	sel, err := metav1.LabelSelectorAsSelector(&ls)
	return sel, err == nil
}

// podLabelsOf is the labels of obj's pods, which may be none: its own for a
// pod, else those of its pod template. ok is false when obj has no pods.
func podLabelsOf(ref stream.ObjectRef, obj *unstructured.Unstructured) (set labels.Set, ok bool) {
	if ref.GVR.Group == "" && ref.GVR.Resource == "pods" {
		return obj.GetLabels(), true
	}
	if _, ok, _ := unstructured.NestedMap(obj.Object, "spec", "template", "spec"); !ok {
		return nil, false
	}
	m, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "template", "metadata", "labels")
	return m, true
}

// claimsOf is the names of the PVCs obj's pod, or pod template, mounts.
func claimsOf(obj *unstructured.Unstructured) []string {
	volumes, ok, _ := unstructured.NestedSlice(obj.Object, "spec", "volumes")
	if !ok {
		volumes, _, _ = unstructured.NestedSlice(obj.Object, "spec", "template", "spec", "volumes")
	}
	var out []string
	for _, v := range volumes {
		m, _ := v.(map[string]any)
		if name, ok, _ := unstructured.NestedString(m, "persistentVolumeClaim", "claimName"); ok {
			out = append(out, name)
		}
	}
	return out
}

// related adds the objects obj depends on or is governed by.
func (g *gatherer) related(obj *unstructured.Unstructured, owners []metav1.OwnerReference) {
	field := func(u *unstructured.Unstructured, path ...string) string {
		s, _, _ := unstructured.NestedString(u.Object, path...)
		return s
	}
	volume := func(claim *unstructured.Unstructured) {
		if claim != nil {
			g.add(g.get(pvsGVR, "", field(claim, "spec", "volumeName")))
		}
	}
	slicesOf := func(service string) {
		for _, s := range g.list(endpointSlicesGVR, labels.Set{"kubernetes.io/service-name": service}.String()) {
			g.add(&s)
		}
	}
	switch group, resource := g.ref.GVR.Group, g.ref.GVR.Resource; {
	case group == "" && resource == "persistentvolumeclaims":
		volume(obj)
		return
	case group == "" && resource == "persistentvolumes":
		g.add(g.get(pvcGVR, field(obj, "spec", "claimRef", "namespace"), field(obj, "spec", "claimRef", "name")))
		return
	case group == "" && resource == "services":
		slicesOf(g.ref.Name)
		return
	}
	if g.ref.Namespace == "" {
		return
	}
	if node := field(obj, "spec", "nodeName"); node != "" {
		g.add(g.get(nodesGVR, "", node))
	}
	for _, name := range claimsOf(obj) {
		claim := g.get(pvcGVR, g.ref.Namespace, name)
		g.add(claim)
		volume(claim)
	}
	set, hasPods := podLabelsOf(g.ref, obj)
	var services []unstructured.Unstructured
	if hasPods {
		services = g.list(servicesGVR, "")
	}
	for _, s := range services {
		selector, _, _ := unstructured.NestedStringMap(s.Object, "spec", "selector")
		if len(selector) > 0 && labels.SelectorFromSet(selector).Matches(set) {
			g.add(&s)
			slicesOf(s.GetName())
		}
	}
	// An autoscaler names its target, which needs no labels.
	targets := append([]metav1.OwnerReference{{Kind: obj.GetKind(), Name: obj.GetName()}}, owners...)
	for _, h := range g.list(hpasGVR, "") {
		kind, name := field(&h, "spec", "scaleTargetRef", "kind"), field(&h, "spec", "scaleTargetRef", "name")
		if slices.ContainsFunc(targets, func(o metav1.OwnerReference) bool { return o.Kind == kind && o.Name == name }) {
			g.add(&h)
		}
	}
	if !hasPods {
		return
	}
	// An empty selector selects every pod of the namespace.
	for _, p := range g.list(pdbsGVR, "") {
		if sel, ok := selectorAt(p.Object, "spec", "selector"); ok && sel.Matches(set) {
			g.add(&p)
		}
	}
	for _, p := range g.list(netpolsGVR, "") {
		if sel, ok := selectorAt(p.Object, "spec", "podSelector"); ok && sel.Matches(set) {
			g.add(&p)
		}
	}
}
