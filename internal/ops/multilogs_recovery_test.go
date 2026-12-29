package ops

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	kubefake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/SeptBlast/spar/internal/apierr"
)

// run follows the session until it returns by itself.
func run(t *testing.T, kube *kubefake.Clientset, opts MultiOptions) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	opts.retryDelay = time.Millisecond
	return StreamMultiLogs(ctx, kube, MultiLogsRequest{Namespace: "ns", Follow: true}, "app=web", func(MultiLog) {}, opts)
}

func TestMultiLogsCredentialFailureIsNotRetried(t *testing.T) {
	plugin := errors.New("getting credentials: exec: failed")
	auth := func(err error) bool { return errors.Is(err, plugin) }
	for _, verb := range []string{"list", "watch"} {
		t.Run(verb, func(t *testing.T) {
			kube := kubefake.NewClientset()
			var calls atomic.Int64
			fail := func(k8stesting.Action) (bool, runtime.Object, error) {
				calls.Add(1)
				return true, nil, plugin
			}
			if verb == "list" {
				kube.PrependReactor("list", "pods", fail)
			} else {
				kube.PrependWatchReactor("pods", func(k8stesting.Action) (bool, watch.Interface, error) {
					calls.Add(1)
					return true, nil, plugin
				})
			}
			err := run(t, kube, MultiOptions{AuthFailure: auth})
			assert.Equal(t, apierr.AuthExpired, apierr.As(err).Code, err)
			assert.EqualValues(t, 1, calls.Load())
		})
	}
}

func TestMultiLogsWatchErrorEvents(t *testing.T) {
	for name, tc := range map[string]struct {
		status *apierrors.StatusError
		want   apierr.Code
	}{
		"forbidden":    {apierrors.NewForbidden(corev1.Resource("pods"), "", errors.New("no")), apierr.Forbidden},
		"unauthorized": {apierrors.NewUnauthorized("expired"), apierr.AuthExpired},
	} {
		t.Run(name, func(t *testing.T) {
			kube := kubefake.NewClientset()
			kube.PrependWatchReactor("pods", func(k8stesting.Action) (bool, watch.Interface, error) {
				w := watch.NewFakeWithChanSize(1, false)
				w.Error(&tc.status.ErrStatus)
				return true, w, nil
			})
			err := run(t, kube, MultiOptions{})
			assert.Equal(t, tc.want, apierr.As(err).Code, err)
		})
	}
}

// A line cut off by a broken stream is delivered again, whole.
func TestMultiLogsFragmentDoesNotAdvanceTheCursor(t *testing.T) {
	_, rec := follow(t, MultiLogsRequest{}, logPod("web-1", "app"))
	eventually(t, func() bool { return rec.writer("web-1/app") != nil }, "open")
	first := rec.writer("web-1/app")
	_, err := io.WriteString(first, "2026-01-02T03:04:05.1Z one\n2026-01-02T03:04:05.2Z tw")
	require.NoError(t, err)
	_ = first.CloseWithError(errors.New("connection reset"))

	eventually(t, func() bool { return rec.writer("web-1/app") != first }, "reopened")
	assert.Equal(t, "2026-01-02T03:04:05.1Z", rec.request("web-1/app").sinceTime.Format(time.RFC3339Nano))
	_, err = io.WriteString(rec.writer("web-1/app"), "2026-01-02T03:04:05.1Z one\n2026-01-02T03:04:05.2Z two\n")
	require.NoError(t, err)
	eventually(t, func() bool { return slices.Contains(rec.lines("web-1/app"), "two") }, "the whole line")
}

// The container restarted, or the pod was replaced, and the watch has not
// said so yet: the old run is not reopened onto the new one's log.
func TestMultiLogsDoesNotReopenAnotherRun(t *testing.T) {
	for name, change := range map[string]func(*corev1.Pod){
		"restart":  func(p *corev1.Pod) { p.Status.ContainerStatuses[0].RestartCount = 1 },
		"replaced": func(p *corev1.Pod) { p.UID = types.UID("other") },
	} {
		t.Run(name, func(t *testing.T) {
			kube, rec := follow(t, MultiLogsRequest{}, logPod("web-1", "app"))
			eventually(t, func() bool { return rec.writer("web-1/app") != nil }, "open")
			kube.PrependReactor("get", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
				if a.GetSubresource() != "" {
					return false, nil, nil
				}
				p := logPod("web-1", "app")
				change(p)
				return true, p, nil
			})
			first := rec.writer("web-1/app")
			_ = first.CloseWithError(errors.New("connection reset"))
			eventually(t, func() bool { return rec.count("web-1/app", SourceEnded) == 1 }, "the old run ends")
			assert.Equal(t, []string{"hello web-1/app"}, rec.lines("web-1/app")[:1])
			require.Never(t, func() bool { return len(rec.lines("web-1/app")) > 1 }, 50*time.Millisecond, 5*time.Millisecond)
		})
	}
}

func restarted(name string) *corev1.Pod {
	p := logPod(name, "app")
	p.Status.ContainerStatuses[0].RestartCount = 1
	return p
}

// The last lines before a crash are still being read when the restart is
// seen: they all arrive, once.
func TestMultiLogsSupersededStreamDrainsItsRun(t *testing.T) {
	kube, rec := follow(t, MultiLogsRequest{}, logPod("web-1", "app"))
	eventually(t, func() bool { return rec.writer("web-1/app") != nil }, "open")
	first := rec.writer("web-1/app")
	eventually(t, func() bool { return len(rec.lines("web-1/app")) == 1 }, "established")
	update(t, kube, rec, restarted("web-1"))
	eventually(t, func() bool { return rec.writer("web-1/app") != first }, "second run")
	_, err := io.WriteString(rec.writer("web-1/app"), "new one\n")
	require.NoError(t, err)
	_, err = io.WriteString(first, "panic: boom\ngoroutine 1\n")
	require.NoError(t, err)
	require.NoError(t, first.Close())

	eventually(t, func() bool { return len(rec.lines("web-1/app")) >= 5 }, "all lines")
	assert.ElementsMatch(t, []string{"hello web-1/app", "hello web-1/app", "new one", "panic: boom", "goroutine 1"}, rec.lines("web-1/app"))
	assert.Zero(t, rec.count("web-1/app", SourceEnded), "the new run still streams")
	// The new run's end is the source's.
	terminate := restarted("web-1")
	terminate.Status.ContainerStatuses[0].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{}}
	update(t, kube, rec, terminate)
	rec.end("web-1/app")
	eventually(t, func() bool { return rec.count("web-1/app", SourceEnded) == 1 }, "ended")
}

// A request with no answer yet may reach the new run: it is cancelled, and
// the old run is read from the previous log instead.
func TestMultiLogsSupersededRequestReadsThePreviousLog(t *testing.T) {
	var opens atomic.Int64
	cancelled := make(chan struct{})
	previous := make(chan LogsRequest, 1)
	tail := int64(7)
	kube, rec := followWith(t, MultiLogsRequest{TailLines: &tail}, func(open openFunc) openFunc {
		return func(ctx context.Context, req LogsRequest) (io.ReadCloser, error) {
			switch {
			case req.Previous:
				previous <- req
				return io.NopCloser(strings.NewReader("2026-01-02T03:04:05Z panic: boom\n")), nil
			case req.Pod == "web-1" && opens.Add(1) == 1:
				<-ctx.Done()
				close(cancelled)
				// An answer that comes too late, from the new run.
				return io.NopCloser(strings.NewReader("hello web-1/app\n")), nil
			}
			return open(ctx, req)
		}
	}, logPod("web-1", "app"))
	eventually(t, func() bool { return opens.Load() == 1 }, "in flight")
	update(t, kube, rec, restarted("web-1"))
	<-cancelled
	req := <-previous
	assert.Equal(t, &tail, req.TailLines)
	eventually(t, func() bool { return len(rec.lines("web-1/app")) >= 2 }, "both runs")
	require.Never(t, func() bool { return len(rec.lines("web-1/app")) > 2 }, 50*time.Millisecond, 5*time.Millisecond)
	assert.ElementsMatch(t, []string{"panic: boom", "hello web-1/app"}, rec.lines("web-1/app"))
}

// A stream that broke before the crash was seen is completed from the
// previous log, from where it got to.
func TestMultiLogsRestartWhileReconnectingReadsThePreviousLog(t *testing.T) {
	previous := make(chan LogsRequest, 1)
	k, rec := followWith(t, MultiLogsRequest{}, func(open openFunc) openFunc {
		return func(ctx context.Context, req LogsRequest) (io.ReadCloser, error) {
			if !req.Previous {
				return open(ctx, req)
			}
			previous <- req
			return io.NopCloser(strings.NewReader("2026-01-02T03:04:05.1Z one\n2026-01-02T03:04:05.2Z panic\n")), nil
		}
	}, logPod("web-1", "app"))
	eventually(t, func() bool { return rec.writer("web-1/app") != nil }, "open")
	first := rec.writer("web-1/app")
	_, err := io.WriteString(first, "2026-01-02T03:04:05.1Z one\n")
	require.NoError(t, err)
	eventually(t, func() bool { return slices.Contains(rec.lines("web-1/app"), "one") }, "line")
	k.PrependReactor("get", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.GetSubresource() != "" {
			return false, nil, nil
		}
		return true, restarted("web-1"), nil
	})
	_ = first.CloseWithError(errors.New("connection reset"))
	eventually(t, func() bool { return rec.count("web-1/app", SourceEnded) == 1 }, "not reopened")
	update(t, k, rec, restarted("web-1"))

	req := <-previous
	assert.Equal(t, "2026-01-02T03:04:05.1Z", req.sinceTime.Format(time.RFC3339Nano))
	eventually(t, func() bool { return slices.Contains(rec.lines("web-1/app"), "panic") }, "the tail")
	n := 0
	for _, l := range rec.lines("web-1/app") {
		if l == "one" {
			n++
		}
	}
	assert.Equal(t, 1, n)
}

// Ending a source must not cost in proportion to every run ever seen.
func TestMultiLogsCompleteDoesNotCopyEveryRun(t *testing.T) {
	m := &multiStream{emit: func(MultiLog) {}, pods: map[types.UID]*corev1.Pod{}, runs: map[sourceKey]*sourceRun{}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "job"}}
	m.pods["job"] = pod
	var key sourceKey
	for i := range int32(5000) {
		key = sourceKey{pod: "job", container: "c", restarts: i}
		m.runs[key] = &sourceRun{source: "job/c", done: true}
	}
	run := m.runs[key]
	allocs := testing.AllocsPerRun(10, func() {
		m.active = 1
		m.complete(key, run, nil)
	})
	assert.Less(t, allocs, 3.0)
}
