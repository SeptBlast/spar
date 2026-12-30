package core

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cache"
	"github.com/SeptBlast/spar/internal/resources"
)

var eventsGVR = resources.GVR{Version: "v1", Resource: "events"}

const (
	// warningWindow is how far back a Warning event counts: the API server's
	// default event TTL.
	warningWindow = time.Hour
	// maxWarningObjects bounds one reply; Total still counts every event.
	maxWarningObjects = 2000
	// maxWarningMessage bounds one message in runes.
	maxWarningMessage = 300
	// warningSyncWait is how long one call waits for a first sync.
	warningSyncWait = 10 * time.Second
	// warningGrace keeps the events informer between the UI's polls, which
	// are 30 s apart, whatever the informer grace setting.
	warningGrace = 2 * time.Minute
)

// ObjectWarning is the recent Warning events about one object: how often,
// and the latest one.
type ObjectWarning struct {
	APIVersion string    `json:"apiVersion"`
	Kind       string    `json:"kind"`
	Namespace  string    `json:"namespace"`
	Name       string    `json:"name"`
	UID        string    `json:"uid"`
	Reason     string    `json:"reason"`
	Message    string    `json:"message"`
	Count      int       `json:"count"`
	LastSeen   time.Time `json:"lastSeen"`
}

// WarningSummary is the recent Warning events: Total occurrences, and the
// involved objects, the most recently warned first.
type WarningSummary struct {
	Total   int             `json:"total"`
	Objects []ObjectWarning `json:"objects"`
	// Syncing says that the events of some namespace are still loading: the
	// summary lacks them, and a later call will have them.
	Syncing bool `json:"syncing"`
}

// Warnings summarises the Warning events of the last hour in the given
// namespaces (empty: the whole cluster) by involved object. It reads the
// informers the Events table uses, scoped the same way (one cluster-wide when
// allowed, else one per permitted namespace), starting them on first use; it
// never dials.
func (c *Core) Warnings(ctx context.Context, clusterID string, namespaces []string) (WarningSummary, error) {
	conn, err := c.conn(ctx, clusterID)
	if err != nil {
		return WarningSummary{}, err
	}
	// Checks list and watch, so no informer starts that RBAC would refuse.
	scopes, err := cache.Scopes(ctx, conn.Kube, eventsGVR, true, namespaces)
	if err != nil {
		return WarningSummary{}, c.apiError(clusterID, conn, err)
	}
	wanted := map[string]bool{}
	for _, ns := range namespaces {
		wanted[ns] = true
	}
	since := time.Now().Add(-warningWindow)
	type object struct{ apiVersion, kind, namespace, name, uid string }
	byObject := map[object]*ObjectWarning{}
	sum := WarningSummary{Objects: []ObjectWarning{}}
	syncCtx, cancel := context.WithTimeout(cache.WithMinGrace(ctx, warningGrace), warningSyncWait)
	defer cancel()
	for _, scope := range scopes {
		err := c.eachEvent(syncCtx, clusterID, scope, func(u *unstructured.Unstructured) error {
			// A cluster-wide informer holds every namespace.
			if len(wanted) > 0 && !wanted[u.GetNamespace()] {
				return nil
			}
			// Most events are Normal: only warnings are worth converting.
			if t, _ := u.Object["type"].(string); t != corev1.EventTypeWarning {
				return nil
			}
			var e corev1.Event
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &e); err != nil {
				return apierr.New(apierr.Internal, "convert event: %v", err)
			}
			it := eventItem(&e)
			if it.LastSeen.Before(since) {
				return nil
			}
			n := max(int(it.Count), 1)
			sum.Total += n
			in := e.InvolvedObject
			k := object{in.APIVersion, in.Kind, in.Namespace, in.Name, string(in.UID)}
			w := byObject[k]
			if w == nil {
				w = &ObjectWarning{APIVersion: k.apiVersion, Kind: k.kind, Namespace: k.namespace, Name: k.name, UID: k.uid}
				byObject[k] = w
			}
			w.Count += n
			if it.LastSeen.After(w.LastSeen) {
				w.LastSeen, w.Reason, w.Message = it.LastSeen, it.Reason, shorten(it.Message, maxWarningMessage)
			}
			return nil
		})
		var loading *cache.SyncTimeoutError
		switch {
		case errors.As(err, &loading):
			sum.Syncing = true
		case err != nil:
			return WarningSummary{}, wrap(err)
		}
	}
	for _, w := range byObject {
		sum.Objects = append(sum.Objects, *w)
	}
	sum.Objects = capWarnings(sum.Objects, maxWarningObjects)
	return sum, nil
}

// capWarnings orders objects, the most recently warned first, and keeps n of
// them: pods before others, as their rows show a marker.
func capWarnings(objects []ObjectWarning, n int) []ObjectWarning {
	recent := func(a, b ObjectWarning) int {
		return cmp.Or(b.LastSeen.Compare(a.LastSeen), cmp.Compare(a.Namespace, b.Namespace),
			cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name))
	}
	slices.SortFunc(objects, recent)
	if len(objects) <= n {
		return objects
	}
	slices.SortStableFunc(objects, func(a, b ObjectWarning) int {
		switch {
		case (a.Kind == "Pod") == (b.Kind == "Pod"):
			return 0
		case a.Kind == "Pod":
			return -1
		}
		return 1
	})
	objects = objects[:n]
	slices.SortFunc(objects, recent)
	return objects
}

func shorten(s string, n int) string {
	runes := 0
	for i := range s {
		if runes == n {
			return s[:i] + "…"
		}
		runes++
	}
	return s
}

// eachEvent calls fn with the events of a scope ("": the cluster) from the
// shared informer.
func (c *Core) eachEvent(ctx context.Context, clusterID, scope string, fn func(*unstructured.Unstructured) error) error {
	h, err := c.cache.Acquire(ctx, cache.Key{Cluster: clusterID, GVR: eventsGVR, Namespace: scope})
	if err != nil {
		return err
	}
	defer h.Release()
	for _, o := range h.Store().List() {
		if u, ok := o.(*unstructured.Unstructured); ok {
			if err := fn(u); err != nil {
				return err
			}
		}
	}
	return nil
}
