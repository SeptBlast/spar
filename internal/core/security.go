package core

import (
	"context"
	"errors"
	"slices"
	"sync"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/pager"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cache"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/security"
	"github.com/SeptBlast/spar/internal/stream"
)

// SecurityFinding is security.Finding.
type SecurityFinding = security.Finding

// SecurityCheck is security.CheckInfo.
type SecurityCheck = security.CheckInfo

// TrivyReport is security.Report.
type TrivyReport = security.Report

// TrivyReportDetail is security.ReportDetail.
type TrivyReportDetail = security.ReportDetail

// SecurityQuery filters SecurityPosture; an empty field matches everything.
type SecurityQuery struct {
	Namespace string `json:"namespace"`
	Severity  string `json:"severity"`
	Check     string `json:"check"`
}

// SecuritySummary counts the findings of the namespace asked for, whatever
// the severity and check filters.
type SecuritySummary struct {
	Total      int            `json:"total"`
	BySeverity map[string]int `json:"bySeverity"`
	ByCheck    map[string]int `json:"byCheck"`
}

// SecurityPosture is one scan of a cluster.
type SecurityPosture struct {
	Findings []SecurityFinding `json:"findings"`
	Summary  SecuritySummary   `json:"summary"`
	Checks   []SecurityCheck   `json:"checks"`
	// Skipped says which resources could not be read; their checks did not
	// run.
	Skipped []string `json:"skipped"`
}

// SecurityFix is the suggested change for one finding. Before is empty for a
// new object.
type SecurityFix struct {
	Ref             stream.ObjectRef `json:"ref"`
	Before          string           `json:"before"`
	After           string           `json:"after"`
	ResourceVersion string           `json:"resourceVersion"`
	Created         bool             `json:"created"`
	Editable        bool             `json:"editable"`
}

// SecurityReports are the Trivy Operator reports of a cluster.
type SecurityReports struct {
	// Types are the report types the cluster serves.
	Types   []string      `json:"types"`
	Reports []TrivyReport `json:"reports"`
	Skipped []string      `json:"skipped"`
}

// reportPageSize pages the report lists: a vulnerability report is large.
const reportPageSize = 100

// securityList reads one resource for a scan from the informer cache, waiting
// for its sync. An access review comes first, so that a resource RBAC hides
// is skipped without marking the cluster degraded.
func (c *Core) securityList(ctx context.Context, id string, conn *cluster.Conn, r security.Resource, namespace string) ([]*unstructured.Unstructured, error) {
	var nss []string
	if namespace != "" && r.Namespaced {
		nss = []string{namespace}
	}
	// Cluster-scoped resources are reviewed too (namespaced true).
	scopes, err := cache.Scopes(ctx, conn.Kube, r.GVR, true, nss)
	if err != nil {
		return nil, c.apiError(id, conn, err)
	}
	var out []*unstructured.Unstructured
	for _, scope := range scopes {
		h, err := c.cache.Acquire(ctx, cache.Key{Cluster: id, GVR: r.GVR, Namespace: scope})
		if err != nil {
			return nil, err
		}
		for _, o := range h.Store().List() {
			u, ok := o.(*unstructured.Unstructured)
			if !ok {
				continue
			}
			switch {
			case namespace == "":
			case r.GVR == security.Namespaces:
				if u.GetName() != namespace {
					continue
				}
			case u.GetNamespace() != namespace:
				continue
			}
			out = append(out, u)
		}
		// The informer stays for its grace period, so a rescan is cheap.
		h.Release()
	}
	return out, nil
}

// SecurityPosture runs the built-in checks (spec §6.9) on a connected
// cluster's informer cache. It only lists and watches, and is allowed on
// read-only clusters. A resource the user may not list is reported in
// Skipped.
func (c *Core) SecurityPosture(ctx context.Context, clusterID string, q SecurityQuery) (SecurityPosture, error) {
	conn, err := c.conn(ctx, clusterID)
	if err != nil {
		return SecurityPosture{}, err
	}
	type result struct {
		items []*unstructured.Unstructured
		err   error
	}
	results := make([]result, len(security.Inputs))
	var wg sync.WaitGroup
	for i, r := range security.Inputs {
		// A namespace's findings leave out cluster-scoped RBAC.
		if q.Namespace != "" && !r.Namespaced && r.GVR != security.Namespaces {
			results[i].err = errOutOfScope
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i].items, results[i].err = c.securityList(ctx, clusterID, conn, r, q.Namespace)
		}()
	}
	wg.Wait()

	out := SecurityPosture{
		Findings: []SecurityFinding{}, Checks: security.Checks(), Skipped: []string{},
		Summary: SecuritySummary{BySeverity: map[string]int{}, ByCheck: map[string]int{}},
	}
	objs := security.Objects{}
	for i, r := range security.Inputs {
		switch err := results[i].err; {
		case err == nil:
			objs[r.GVR] = results[i].items
		case errors.Is(err, errOutOfScope):
		default:
			e := apierr.As(err)
			if e.Code != apierr.Forbidden && e.Code != apierr.NotFound {
				return SecurityPosture{}, e
			}
			if !r.Namespaced {
				e = apierr.New(apierr.Forbidden, "no permission to list and watch %s", r.GVR.Resource)
			}
			out.Skipped = append(out.Skipped, r.GVR.Resource+": "+e.Message)
		}
	}
	for _, f := range security.Scan(clusterID, objs) {
		if !inNamespace(f.Ref, q.Namespace) {
			continue
		}
		out.Summary.Total++
		out.Summary.BySeverity[f.Severity]++
		out.Summary.ByCheck[f.Check]++
		if (q.Severity == "" || q.Severity == f.Severity) && (q.Check == "" || q.Check == f.Check) {
			out.Findings = append(out.Findings, f)
		}
	}
	return out, nil
}

var errOutOfScope = errors.New("not read for one namespace")

// inNamespace reports whether a finding on ref belongs to namespace ("" =
// all): an object in it, or the Namespace itself.
func inNamespace(ref stream.ObjectRef, namespace string) bool {
	return namespace == "" || ref.Namespace == namespace || ref.GVR == security.Namespaces && ref.Name == namespace
}

// SecurityFix is the suggested fix of one finding: the object as it is now and
// as it would pass the check. Nothing is changed; applying it goes through
// Apply.
func (c *Core) SecurityFix(ctx context.Context, ref stream.ObjectRef, check string) (SecurityFix, error) {
	// Secrets are never a target, so their values never reach a diff.
	if !security.Targets(check, ref.GVR) {
		return SecurityFix{}, apierr.New(apierr.Invalid, "check %q does not apply to %s", check, ref.GVR.Resource)
	}
	conn, err := c.conn(ctx, ref.Cluster)
	if err != nil {
		return SecurityFix{}, err
	}
	u, err := resourceFor(conn.Dynamic, ref).Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		return SecurityFix{}, c.apiError(ref.Cluster, conn, err)
	}
	s, ok := security.Fix(check, u)
	if !ok {
		return SecurityFix{}, apierr.New(apierr.NotFound, "%s no longer fails this check; scan again", ref.Name)
	}
	before := u
	if !s.Editable && !s.Created {
		// Only good for making the object anew: drop what the cluster set.
		before = u.DeepCopy()
		forRecreate(before)
		forRecreate(s.Object)
		unstructured.RemoveNestedField(s.Object.Object, "spec", "ephemeralContainers")
	}
	after, err := render(ref, s.Object, false)
	if err != nil {
		return SecurityFix{}, err
	}
	fix := SecurityFix{Ref: ref, After: after.YAML, Created: s.Created, Editable: s.Editable}
	if !s.Created {
		now, err := render(ref, before, false)
		if err != nil {
			return SecurityFix{}, err
		}
		fix.Before, fix.ResourceVersion = now.YAML, u.GetResourceVersion()
	}
	return fix, nil
}

// forRecreate removes from a Pod or Job what the cluster set, so that its
// YAML can create it again.
func forRecreate(u *unstructured.Unstructured) {
	unstructured.RemoveNestedField(u.Object, "status")
	for _, f := range []string{"uid", "resourceVersion", "creationTimestamp", "generation", "managedFields", "ownerReferences", "selfLink"} {
		unstructured.RemoveNestedField(u.Object, "metadata", f)
	}
	unstructured.RemoveNestedField(u.Object, "metadata", "annotations", lastAppliedAnnotation)
	switch u.GetKind() {
	case "Pod":
		unstructured.RemoveNestedField(u.Object, "spec", "nodeName")
	case "Job":
		// The selector and its labels are generated from the Job's uid.
		if manual, _, _ := unstructured.NestedBool(u.Object, "spec", "manualSelector"); manual {
			return
		}
		unstructured.RemoveNestedField(u.Object, "spec", "selector")
		for _, path := range [][]string{{"metadata", "labels"}, {"spec", "template", "metadata", "labels"}} {
			for _, label := range []string{"controller-uid", "batch.kubernetes.io/controller-uid"} {
				unstructured.RemoveNestedField(u.Object, append(slices.Clone(path), label)...)
			}
		}
	}
}

// trivyTypes are the served Trivy Operator report resources.
func trivyTypes(ts *typeSet) map[string]resources.GVR {
	out := map[string]resources.GVR{}
	for _, rt := range ts.types {
		if rt.GVR.Group != security.TrivyGroup {
			continue
		}
		if t, ok := security.TrivyResourceFor(rt.GVR.Resource); ok {
			out[t.Resource] = rt.GVR
		}
	}
	return out
}

// eachListed pages through the objects of gvr in namespace ("" = all).
func (c *Core) eachListed(ctx context.Context, id string, conn *cluster.Conn, gvr resources.GVR, namespace string, fn func(*unstructured.Unstructured)) error {
	pg := pager.New(func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
		return conn.Dynamic.Resource(gvr.ToSchema()).Namespace(namespace).List(ctx, opts)
	})
	pg.PageSize = reportPageSize
	// Reports are large: hold one page ahead at most, not the pager's ten.
	pg.PageBufferSize = 0
	err := pg.EachListItem(ctx, metav1.ListOptions{}, func(o runtime.Object) error {
		if u, ok := o.(*unstructured.Unstructured); ok {
			fn(u)
		}
		return nil
	})
	if err != nil {
		return c.apiError(id, conn, err)
	}
	return nil
}

// SecurityReports lists the Trivy Operator reports the cluster serves, with
// their severity counts. It is empty, with no Types, without the operator.
// Spar runs no scanner. Allowed on read-only clusters.
func (c *Core) SecurityReports(ctx context.Context, clusterID, namespace string) (SecurityReports, error) {
	conn, err := c.conn(ctx, clusterID)
	if err != nil {
		return SecurityReports{}, err
	}
	ts, err := c.typesFor(ctx, clusterID)
	if err != nil {
		return SecurityReports{}, err
	}
	return c.listReports(ctx, clusterID, conn, trivyTypes(ts), namespace)
}

// listReports reads the served report types. A type that cannot be read, in
// whole or part, is named in Skipped and the others are still returned; only
// expired credentials fail the call.
func (c *Core) listReports(ctx context.Context, clusterID string, conn *cluster.Conn, served map[string]resources.GVR, namespace string) (SecurityReports, error) {
	out := SecurityReports{Types: []string{}, Reports: []TrivyReport{}, Skipped: []string{}}
	for _, t := range security.TrivyResources {
		gvr, ok := served[t.Resource]
		if !ok {
			continue
		}
		out.Types = append(out.Types, t.Type)
		err := c.eachListed(ctx, clusterID, conn, gvr, namespace, func(u *unstructured.Unstructured) {
			ref := stream.ObjectRef{Cluster: clusterID, GVR: gvr, Namespace: u.GetNamespace(), Name: u.GetName()}
			out.Reports = append(out.Reports, security.ReadReport(ref, t.Type, u))
		})
		if err != nil {
			e := apierr.As(err)
			if e.Code == apierr.AuthExpired {
				return SecurityReports{}, e
			}
			out.Skipped = append(out.Skipped, t.Resource+": "+e.Message)
		}
	}
	c.nameDeployments(ctx, clusterID, conn, namespace, out.Reports)
	return out, nil
}

// nameDeployments attributes the reports on a Deployment's ReplicaSet to the
// Deployment. It reads the ReplicaSets' metadata only: from a running informer
// when there is one, else by a metadata list. Without access to them the
// reports keep their names.
func (c *Core) nameDeployments(ctx context.Context, id string, conn *cluster.Conn, namespace string, reports []TrivyReport) {
	if !slices.ContainsFunc(reports, func(r TrivyReport) bool { return r.WorkloadKind == "ReplicaSet" }) {
		return
	}
	owners := map[string]string{}
	add := func(rs metav1.Object) {
		if o := metav1.GetControllerOfNoCopy(rs); o != nil && o.Kind == "Deployment" {
			owners[rs.GetNamespace()+"/"+rs.GetName()] = o.Name
		}
	}
	items, cached := c.cache.PeekList(cache.Key{Cluster: id, GVR: security.ReplicaSets, Namespace: namespace})
	if cached {
		for _, o := range items {
			if u, ok := o.(*unstructured.Unstructured); ok {
				add(u)
			}
		}
	} else {
		pg := pager.New(func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
			return conn.Metadata.Resource(security.ReplicaSets.ToSchema()).Namespace(namespace).List(ctx, opts)
		})
		pg.PageBufferSize = 0
		err := pg.EachListItem(ctx, metav1.ListOptions{}, func(o runtime.Object) error {
			if m, ok := o.(*metav1.PartialObjectMetadata); ok {
				add(m)
			}
			return nil
		})
		if err != nil {
			return
		}
	}
	for i := range reports {
		r := &reports[i]
		if name, ok := owners[r.Ref.Namespace+"/"+r.WorkloadName]; ok && r.WorkloadKind == "ReplicaSet" {
			r.WorkloadKind, r.WorkloadName = "Deployment", name
		}
	}
}

// SecurityReport reads one Trivy Operator report with its findings.
func (c *Core) SecurityReport(ctx context.Context, ref stream.ObjectRef) (TrivyReportDetail, error) {
	t, ok := security.TrivyResourceFor(ref.GVR.Resource)
	if !ok || ref.GVR.Group != security.TrivyGroup {
		return TrivyReportDetail{}, apierr.New(apierr.Invalid, "%s is not a Trivy Operator report", ref.GVR.Resource)
	}
	conn, err := c.conn(ctx, ref.Cluster)
	if err != nil {
		return TrivyReportDetail{}, err
	}
	u, err := resourceFor(conn.Dynamic, ref).Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		return TrivyReportDetail{}, c.apiError(ref.Cluster, conn, err)
	}
	return security.ReadReportDetail(ref, t, u), nil
}
