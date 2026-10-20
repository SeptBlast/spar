//go:build envtest && perf

package envtest

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/stream"
)

const (
	perfPods       = 10000
	perfNamespaces = 20
	perfWorkers    = 50
	perfBudget     = time.Second
	perfHeapLimit  = 300 << 20
)

// TestPerfSnapshot10kPods measures how long an pods snapshot over the 20 perf namespaces
// takes over 10,000 pods once the informer is warm. It is a Test (not a
// testing.B) because it is a single, expensive measurement and `make perf`
// selects it with -run Perf.
func TestPerfSnapshot10kPods(t *testing.T) {
	ctx := context.Background()
	// Namespace names are unique per call, and the measured query is scoped to
	// them, so the test stays correct next to the rest of the suite.
	nsNames := make([]string, perfNamespaces)
	for i := range nsNames {
		nsNames[i] = createNamespace(t, fmt.Sprintf("perf-%02d", i))
	}

	start := time.Now()
	var next, failed atomic.Int64
	var wg sync.WaitGroup
	for range perfWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= perfPods {
					return
				}
				ns := nsNames[i%perfNamespaces]
				if _, err := adminKube.CoreV1().Pods(ns).Create(ctx, podSpec(fmt.Sprintf("pod-%05d", i), map[string]string{"app": "perf"}), metav1.CreateOptions{}); err != nil {
					failed.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	require.Zero(t, failed.Load(), "pod creation failures")
	t.Logf("created %d pods in %d namespaces in %s", perfPods, perfNamespaces, time.Since(start).Round(time.Millisecond))

	b := adminBackend(t, backendOpts{grace: 30 * time.Second})
	q := stream.Query{Clusters: []string{b.id}, GVR: podsGVR, Namespaces: nsNames}

	// Warm the informer: subscribe, then unsubscribe, staying inside the grace.
	coldStart := time.Now()
	warm, err := b.core.Subscribe(ctx, q)
	require.NoError(t, err)
	cold := time.Since(coldStart)
	snap, _, ok := b.ev.find(warm, stream.EventSnapshot, 0)
	require.True(t, ok)
	require.Len(t, rowsOf(t, snap.Rows), perfPods)
	require.NoError(t, b.core.Unsubscribe(ctx, warm))
	d, err := b.core.Debug(ctx)
	require.NoError(t, err)
	require.NotZero(t, d.ActiveInformers, "informer must still be alive inside the grace period")

	// Measured run: Subscribe returns after the snapshot has been emitted.
	measureStart := time.Now()
	sub, err := b.core.Subscribe(ctx, q)
	elapsed := time.Since(measureStart)
	require.NoError(t, err)
	snap, _, ok = b.ev.find(sub, stream.EventSnapshot, 0)
	require.True(t, ok)
	require.Len(t, rowsOf(t, snap.Rows), perfPods)

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	heapMB := float64(ms.HeapInuse) / (1 << 20)
	runtime.GC()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)

	d, err = b.core.Debug(ctx)
	require.NoError(t, err)
	watchList, pages := "unknown", 0
	for _, st := range d.Timings {
		if st.GVR == "/v1, Resource=pods" {
			watchList, pages = fmt.Sprint(st.WatchList), pages+st.Pages
		}
	}
	t.Logf("cold first snapshot (informer sync + snapshot): %s", cold.Round(time.Millisecond))
	t.Logf("warm snapshot (Subscribe to snapshot event): %s (budget %s)", elapsed.Round(time.Microsecond), perfBudget)
	t.Logf("HeapInuse after snapshot: %.1f MiB (after GC: %.1f MiB, limit %d MiB)", heapMB, float64(after.HeapInuse)/(1<<20), perfHeapLimit>>20)
	t.Logf("WatchList streaming: %s, LIST pages %d (KUBE_FEATURE_WatchListClient=%q)", watchList, pages, os.Getenv("KUBE_FEATURE_WatchListClient"))

	require.Less(t, elapsed, perfBudget, "warm all-namespace snapshot of %d pods", perfPods)
	require.Less(t, ms.HeapInuse, uint64(perfHeapLimit), "HeapInuse after snapshot")
}
