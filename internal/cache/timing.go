package cache

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	toolscache "k8s.io/client-go/tools/cache"
)

// maxTimings is how many SyncTiming records a Manager keeps.
const maxTimings = 50

// SyncTiming breaks down one informer's cold start. Durations are
// milliseconds since the informer was started (SSAR: the scope checks that
// preceded it).
type SyncTiming struct {
	Cluster string `json:"cluster"`
	GVR     string `json:"gvr"`
	// Scope is the informer's namespace, or "" for cluster-wide.
	Scope string `json:"scope"`
	// SSAR is the time the subscription spent on access reviews before
	// starting this informer.
	SSAR int64 `json:"ssarMs"`
	// FirstList is the time until the first LIST page returned, or until the
	// WatchList stream was opened.
	FirstList int64 `json:"firstListMs"`
	// Synced is the time until the informer's store was fully populated.
	Synced int64 `json:"syncedMs"`
	// Objects is the store size at sync.
	Objects int64 `json:"objects"`
	// Pages is the number of LIST requests the initial sync took (0 when
	// served by WatchList).
	Pages int `json:"pages"`
	// WatchList reports that the initial sync was served by a WatchList
	// (sendInitialEvents) stream rather than LIST.
	WatchList bool `json:"watchList"`
}

type ssarKey struct{}

// WithSSAR records on ctx how long the caller spent on access reviews before
// calling Acquire, so the informer started by that Acquire can report it.
func WithSSAR(ctx context.Context, d time.Duration) context.Context {
	return context.WithValue(ctx, ssarKey{}, d)
}

func ssarFrom(ctx context.Context) time.Duration {
	d, _ := ctx.Value(ssarKey{}).(time.Duration)
	return d
}

// syncProbe observes one informer's initial sync.
type syncProbe struct {
	start     time.Time
	ssar      time.Duration
	pages     atomic.Int32
	watchList atomic.Bool
	firstList atomic.Int64 // ms; -1 until set
}

func newSyncProbe(ssar time.Duration) *syncProbe {
	p := &syncProbe{start: time.Now(), ssar: ssar}
	p.firstList.Store(-1)
	return p
}

func (p *syncProbe) since() int64 { return time.Since(p.start).Milliseconds() }

func (p *syncProbe) markFirst() { p.firstList.CompareAndSwap(-1, p.since()) }

// listWatch wraps the informer's ListWatch functions to count LIST pages and
// detect WatchList streams. Counting stops once the store has synced.
func (p *syncProbe) listWatch(list func(context.Context, metav1.ListOptions) (runtime.Object, error),
	watchFn func(context.Context, metav1.ListOptions) (watch.Interface, error), synced *atomic.Bool,
) *toolscache.ListWatch {
	return &toolscache.ListWatch{
		ListWithContextFunc: func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
			obj, err := list(ctx, o)
			if !synced.Load() {
				p.pages.Add(1)
				if err == nil {
					p.markFirst()
				}
			}
			return obj, err
		},
		WatchFuncWithContext: func(ctx context.Context, o metav1.ListOptions) (watch.Interface, error) {
			w, err := watchFn(ctx, o)
			if err == nil && !synced.Load() && o.SendInitialEvents != nil && *o.SendInitialEvents {
				p.watchList.Store(true)
				p.markFirst()
			}
			return w, err
		},
	}
}

func (p *syncProbe) result(k Key, objects int) SyncTiming {
	first := p.firstList.Load()
	if first < 0 {
		first = 0
	}
	t := SyncTiming{
		Cluster:   k.Cluster,
		GVR:       k.GVR.ToSchema().String(),
		Scope:     k.Namespace,
		SSAR:      p.ssar.Milliseconds(),
		FirstList: first,
		Synced:    p.since(),
		Objects:   int64(objects),
		WatchList: p.watchList.Load(),
	}
	if !t.WatchList {
		t.Pages = int(p.pages.Load())
	}
	return t
}

// timingLog is a bounded ring of SyncTiming records.
type timingLog struct {
	mu  sync.Mutex
	buf []SyncTiming
}

func (l *timingLog) add(t SyncTiming) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, t)
	if n := len(l.buf) - maxTimings; n > 0 {
		l.buf = append([]SyncTiming(nil), l.buf[n:]...)
	}
}

func (l *timingLog) list() []SyncTiming {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]SyncTiming(nil), l.buf...)
}

// Timings returns the cold-start timings of the last informers started,
// oldest first.
func (m *Manager) Timings() []SyncTiming { return m.timings.list() }
