package ops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	kubefake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func logPod(name string, containers ...string) *corev1.Pod {
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", UID: types.UID("uid-" + name), Labels: map[string]string{"app": "web"}}}
	for _, c := range containers {
		p.Status.ContainerStatuses = append(p.Status.ContainerStatuses, corev1.ContainerStatus{
			Name: c, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
		})
	}
	return p
}

// multiRec records a multi-pod log session. A source's stream prints one
// line and then, when following, stays open until the test ends it.
type multiRec struct {
	mu       sync.Mutex
	messages []MultiLog
	open     map[string]*io.PipeWriter
	requests map[string]LogsRequest
}

func (r *multiRec) emit(m MultiLog) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.messages = append(r.messages, m)
}

func (r *multiRec) opener(_ context.Context, req LogsRequest) (io.ReadCloser, error) {
	source := req.Pod + "/" + req.Container
	if !req.Follow {
		return io.NopCloser(strings.NewReader("hello " + source + "\n")), nil
	}
	pr, pw := io.Pipe()
	// The greeting is written before the test can see the writer.
	hello := make(chan struct{})
	go func() {
		close(hello)
		_, _ = fmt.Fprintf(pw, "hello %s\n", source)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.open[source] = pw
	}()
	<-hello
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests[source] = req
	return pr, nil
}

func (r *multiRec) writer(source string) *io.PipeWriter {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.open[source]
}

func (r *multiRec) request(source string) LogsRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.requests[source]
}

func (r *multiRec) lines(source string) (out []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.messages {
		if m.Source == source {
			out = append(out, m.Lines...)
		}
	}
	return out
}

// count is how many messages of state (or, for "", lines) source has.
func (r *multiRec) count(source, state string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, m := range r.messages {
		if m.Source == source && m.State == state {
			n += max(1, len(m.Lines))
		}
	}
	return n
}

func (r *multiRec) sources(state string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, m := range r.messages {
		if m.State == state {
			out = append(out, m.Source)
		}
	}
	slices.Sort(out)
	return out
}

func (r *multiRec) end(source string) {
	if pw := r.writer(source); pw != nil {
		_ = pw.Close()
	}
}

// follow starts a following session over objs and returns once it watches.
func follow(t *testing.T, req MultiLogsRequest, objs ...runtime.Object) (*kubefake.Clientset, *multiRec) {
	t.Helper()
	return followWith(t, req, nil, objs...)
}

type openFunc = func(context.Context, LogsRequest) (io.ReadCloser, error)

// followWith is follow with wrap around the recorder's opener.
func followWith(t *testing.T, req MultiLogsRequest, wrap func(openFunc) openFunc, objs ...runtime.Object) (*kubefake.Clientset, *multiRec) {
	t.Helper()
	kube := kubefake.NewClientset(objs...)
	watching := make(chan struct{}, 8)
	kube.PrependWatchReactor("pods", func(a k8stesting.Action) (bool, watch.Interface, error) {
		w, err := kube.Tracker().Watch(a.GetResource(), a.GetNamespace())
		watching <- struct{}{}
		return true, w, err
	})
	rec := &multiRec{open: map[string]*io.PipeWriter{}, requests: map[string]LogsRequest{}}
	open := rec.opener
	if wrap != nil {
		open = wrap(open)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	req.Namespace, req.Follow = "ns", true
	go func() {
		done <- StreamMultiLogs(ctx, kube, req, "app=web", rec.emit, MultiOptions{open: open, retryDelay: time.Millisecond, Log: LogOptions{FlushInterval: time.Millisecond}})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			assert.ErrorIs(t, err, context.Canceled)
		case <-time.After(5 * time.Second):
			t.Error("the session did not stop")
		}
	})
	select {
	case <-watching:
	case <-time.After(5 * time.Second):
		t.Fatal("no watch")
	}
	return kube, rec
}

func eventually(t *testing.T, f func() bool, what string) {
	t.Helper()
	require.Eventually(t, f, 5*time.Second, time.Millisecond, what)
}

// update stores pod and waits until the session has seen it: a marker pod
// created after it starts streaming.
func update(t *testing.T, kube *kubefake.Clientset, rec *multiRec, pod *corev1.Pod) {
	t.Helper()
	ctx := context.Background()
	_, err := kube.CoreV1().Pods("ns").Update(ctx, pod, metav1.UpdateOptions{})
	require.NoError(t, err)
	marker := logPod(fmt.Sprintf("zz-marker-%d", markers.Add(1)), "app")
	_, err = kube.CoreV1().Pods("ns").Create(ctx, marker, metav1.CreateOptions{})
	require.NoError(t, err)
	eventually(t, func() bool {
		return rec.count(marker.Name+"/app", SourceStreaming)+rec.count(marker.Name+"/app", SourceSkipped) > 0
	}, "the update was not seen")
}

var markers atomic.Int64

// terminate reports the pod's one container as ended.
func terminate(t *testing.T, kube *kubefake.Clientset, rec *multiRec, name string) {
	t.Helper()
	p := logPod(name, "app")
	p.Status.ContainerStatuses[0].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{}}
	update(t, kube, rec, p)
}

// A broken stream of a running container is reopened from the last line it
// delivered, without repeating any.
func TestMultiLogsReopensABrokenStream(t *testing.T) {
	for name, cause := range map[string]error{"error": errors.New("http2: client connection lost"), "clean EOF": nil} {
		t.Run(name, func(t *testing.T) {
			_, rec := follow(t, MultiLogsRequest{}, logPod("web-1", "app"))
			eventually(t, func() bool { return rec.writer("web-1/app") != nil }, "open")
			first := rec.writer("web-1/app")
			_, err := io.WriteString(first, "2026-01-02T03:04:05.1Z one\n2026-01-02T03:04:05.2Z two\n")
			require.NoError(t, err)
			eventually(t, func() bool { return slices.Contains(rec.lines("web-1/app"), "two") }, "lines")
			_ = first.CloseWithError(cause)

			eventually(t, func() bool { return rec.writer("web-1/app") != first }, "reopened")
			assert.Equal(t, 1, rec.count("web-1/app", SourceReconnecting))
			assert.Zero(t, rec.count("web-1/app", SourceEnded)+rec.count("web-1/app", SourceError))
			req := rec.request("web-1/app")
			assert.Equal(t, "2026-01-02T03:04:05.2Z", req.sinceTime.Format(time.RFC3339Nano))
			// The server resends the whole second.
			_, err = io.WriteString(rec.writer("web-1/app"), "2026-01-02T03:04:05.1Z one\n2026-01-02T03:04:05.2Z two\n2026-01-02T03:04:06Z three\n")
			require.NoError(t, err)
			eventually(t, func() bool { return slices.Contains(rec.lines("web-1/app"), "three") }, "resumed")
			assert.Equal(t, []string{"hello web-1/app", "one", "two", "hello web-1/app", "three"}, rec.lines("web-1/app"))
		})
	}
}

// The new run may be seen before the old stream ends: the source lives on.
func TestMultiLogsOverlappingRunsDoNotEndTheSource(t *testing.T) {
	kube, rec := follow(t, MultiLogsRequest{}, logPod("web-1", "app"))
	eventually(t, func() bool { return rec.writer("web-1/app") != nil }, "open")
	first := rec.writer("web-1/app")
	restarted := logPod("web-1", "app")
	restarted.Status.ContainerStatuses[0].RestartCount = 1
	update(t, kube, rec, restarted)
	eventually(t, func() bool { return rec.count("web-1/app", SourceStreaming) == 2 }, "second run")
	_ = first.Close()
	// Seen once a later update is.
	require.Never(t, func() bool { return rec.count("web-1/app", SourceEnded) > 0 }, 100*time.Millisecond, 5*time.Millisecond)
}

// A crash-looping container over the cap must not queue one stream per restart.
func TestMultiLogsOverCapRestartsKeepOneRun(t *testing.T) {
	var pods []runtime.Object
	for i := range MaxLogSources + 1 {
		pods = append(pods, logPod(fmt.Sprintf("web-%02d", i), "app"))
	}
	kube, rec := follow(t, MultiLogsRequest{}, pods...)
	eventually(t, func() bool { return len(rec.sources(SourceSkipped)) == 1 }, "over the cap")
	for restarts := range int32(3) {
		p := logPod("web-50", "app")
		p.Status.ContainerStatuses[0].RestartCount = restarts + 1
		update(t, kube, rec, p)
	}
	for i := range 4 {
		name := fmt.Sprintf("web-%02d", i)
		terminate(t, kube, rec, name)
		eventually(t, func() bool { return rec.writer(name+"/app") != nil }, "open")
		rec.end(name + "/app")
		eventually(t, func() bool { return rec.count(name+"/app", SourceEnded) == 1 }, "ended")
	}
	assert.Equal(t, 1, rec.count("web-50/app", SourceStreaming))
}

func TestMultiLogsNewPodsJoinAndEndedAreMarked(t *testing.T) {
	ctx := context.Background()
	tail := int64(7)
	kube, rec := follow(t, MultiLogsRequest{TailLines: &tail}, logPod("web-1", "app", "proxy"))
	eventually(t, func() bool { return rec.count("web-1/app", "") == 1 && rec.count("web-1/proxy", "") == 1 }, "initial lines")

	// A rollout: a new pod appears, then the old one goes.
	waiting := logPod("web-2", "app")
	waiting.Status.ContainerStatuses[0].State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}}
	pods := kube.CoreV1().Pods("ns")
	_, err := pods.Create(ctx, waiting, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = pods.Update(ctx, logPod("web-2", "app"), metav1.UpdateOptions{})
	require.NoError(t, err)
	eventually(t, func() bool { return rec.count("web-2/app", "") == 1 }, "the new pod joins")
	assert.Equal(t, 1, rec.count("web-2/app", SourceStreaming))
	rec.mu.Lock()
	assert.Equal(t, &tail, rec.requests["web-1/app"].TailLines)
	assert.Nil(t, rec.requests["web-2/app"].TailLines, "a pod that joins is read from its start")
	rec.mu.Unlock()

	require.NoError(t, pods.Delete(ctx, "web-1", metav1.DeleteOptions{}))
	eventually(t, func() bool { rec.end("web-1/app"); return rec.count("web-1/app", SourceEnded) == 1 }, "ended")
	eventually(t, func() bool { return rec.count("web-1/app", SourceEnded) == 1 }, "ended")

	// A restart is streamed again, under the same source.
	restarted := logPod("web-2", "app")
	restarted.Status.ContainerStatuses[0].RestartCount = 1
	terminate(t, kube, rec, "web-2")
	rec.end("web-2/app")
	eventually(t, func() bool { return rec.count("web-2/app", SourceEnded) == 1 }, "first run ended")
	_, err = pods.Update(ctx, restarted, metav1.UpdateOptions{})
	require.NoError(t, err)
	eventually(t, func() bool { return rec.count("web-2/app", "") == 2 }, "second run")
}

func TestMultiLogsOneContainer(t *testing.T) {
	_, rec := follow(t, MultiLogsRequest{Container: "proxy"}, logPod("web-1", "app", "proxy"), logPod("web-2", "app", "proxy"))
	eventually(t, func() bool { return rec.count("web-2/proxy", "") == 1 }, "lines")
	assert.Equal(t, []string{"web-1/proxy", "web-2/proxy"}, rec.sources(SourceStreaming))
}

func TestMultiLogsSourceCap(t *testing.T) {
	var pods []runtime.Object
	for i := range MaxLogSources + 2 {
		pods = append(pods, logPod(fmt.Sprintf("web-%02d", i), "app"))
	}
	kube, rec := follow(t, MultiLogsRequest{}, pods...)
	eventually(t, func() bool { return len(rec.sources(SourceSkipped)) == 2 }, "the cap is reported")
	assert.Len(t, rec.sources(SourceStreaming), MaxLogSources)
	assert.Equal(t, []string{"web-50/app", "web-51/app"}, rec.sources(SourceSkipped))

	eventually(t, func() bool { return rec.count("web-00/app", "") == 1 }, "stream open")
	terminate(t, kube, rec, "web-00")
	rec.end("web-00/app")
	eventually(t, func() bool { return rec.count("web-50/app", "") == 1 }, "a waiting source takes the slot")
	assert.Zero(t, rec.count("web-51/app", SourceStreaming))
}

func TestMultiLogsWithoutFollowEndsWithItsSources(t *testing.T) {
	kube := kubefake.NewClientset(logPod("web-1", "app"), logPod("web-2", "app"))
	rec := &multiRec{}
	err := StreamMultiLogs(context.Background(), kube, MultiLogsRequest{Namespace: "ns"}, "app=web", rec.emit, MultiOptions{open: rec.opener})
	require.NoError(t, err)
	assert.Equal(t, 1, rec.count("web-1/app", ""))
	assert.Equal(t, []string{"web-1/app", "web-2/app"}, rec.sources(SourceEnded))
}
