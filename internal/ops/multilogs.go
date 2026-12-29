package ops

import (
	"context"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"

	"github.com/SeptBlast/spar/internal/apierr"
)

// MaxLogSources caps the containers one multi-pod log session streams at a
// time. A source over the cap is reported as SourceSkipped and starts when
// another one ends.
const MaxLogSources = 50

// The states of one source of a multi-pod log session.
const (
	SourceStreaming = "streaming"
	// SourceReconnecting: the stream broke while there is more to read.
	SourceReconnecting = "reconnecting"
	SourceEnded        = "ended"
	SourceSkipped      = "skipped"
	SourceError        = "error"
)

const (
	// listTimeout bounds each pod list of a multi-pod log session.
	listTimeout = 30 * time.Second
	// deletedDrain is how long a deleted pod's streams may still deliver.
	deletedDrain  = 10 * time.Second
	maxWatchRetry = 30 * time.Second
	// healthyWatch is how long a watch lasts before its end is routine
	// (the server closes every watch) rather than a failure to back off.
	healthyWatch = 10 * time.Second
)

// MultiLogsRequest selects the pods whose logs are merged: the pods of the
// workload Resource/Name, or those matching Selector when Resource is empty.
type MultiLogsRequest struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	// Resource is "deployments", "statefulsets", "daemonsets",
	// "replicasets", "jobs" or "services".
	Resource string `json:"resource"`
	Name     string `json:"name"`
	Selector string `json:"selector"`
	// Container limits the session to one container name; empty means all
	// init and main containers.
	Container  string `json:"container"`
	Follow     bool   `json:"follow"`
	Timestamps bool   `json:"timestamps"`
	// TailLines and SinceSeconds apply to the pods there at the start; pods
	// and container restarts that appear later are streamed from their start.
	TailLines    *int64 `json:"tailLines,omitempty"`
	SinceSeconds *int64 `json:"sinceSeconds,omitempty"`
}

// MultiLog is one message of a multi-pod log session: a batch of lines of
// Source, or (State set) a change of its state.
type MultiLog struct {
	Source string // "pod/container"
	Lines  []string
	State  string
	Err    *apierr.Error
}

// MultiOptions tunes StreamMultiLogs. Zero values select the defaults.
type MultiOptions struct {
	Log LogOptions

	// open overrides how one container's stream is opened (tests).
	open func(ctx context.Context, req LogsRequest) (io.ReadCloser, error)
	// retryDelay is the first delay before listing again (tests).
	retryDelay time.Duration
}

// sourceKey is one run of one container: a restart is a new source run.
type sourceKey struct {
	pod       types.UID
	container string
	restarts  int32
}

// sourceRun is streaming (cancel set), waiting to reopen, skipped, done, or
// not started yet. A streaming or waiting one holds a slot.
type sourceRun struct {
	source  string
	initial bool // present at the start: TailLines and SinceSeconds apply
	cancel  context.CancelFunc
	waiting bool
	done    bool
	skipped bool // reported as over the cap and not yet started
	at      cursor
	delay   time.Duration // before the last reopen
}

// cursor is where a stream got to: the last line's timestamp and how many
// lines carried it.
type cursor struct {
	last time.Time
	n    int
}

// filter advances c over lines read with timestamps, drops those before the
// point the stream resumed from (the API's SinceTime has whole seconds) and
// strips the timestamps unless keep.
func (c *cursor) filter(resumed cursor, keep bool) func([]string) []string {
	skip := resumed.n
	return func(lines []string) []string {
		out := lines[:0]
		for _, line := range lines {
			stamp, rest, ok := strings.Cut(line, " ")
			ts, err := time.Parse(time.RFC3339Nano, stamp)
			if !ok || err != nil {
				out = append(out, line)
				continue
			}
			switch {
			case ts.Before(resumed.last):
				continue
			case ts.Equal(resumed.last) && skip > 0:
				skip--
				continue
			case ts.After(c.last):
				c.last, c.n = ts, 1
			case ts.Equal(c.last):
				c.n++
			}
			if !keep {
				line = rest
			}
			out = append(out, line)
		}
		return out
	}
}

type sourceEnd struct {
	key sourceKey
	err error
	at  cursor
	got bool // the stream delivered lines
}

type multiStream struct {
	kube     kubernetes.Interface
	req      MultiLogsRequest
	selector string
	emit     func(MultiLog)
	opts     MultiOptions

	ctx    context.Context
	wg     sync.WaitGroup
	ends   chan sourceEnd
	reopen chan sourceKey
	pods   map[types.UID]*corev1.Pod
	runs   map[sourceKey]*sourceRun
	active int
}

// StreamMultiLogs merges the logs of the pods matching selector (in
// req.Namespace) until ctx ends. With req.Follow it watches the pods, so
// that new ones join; without it, it returns once every source ended. emit
// is called concurrently and each batch keeps the StreamLogs caps.
func StreamMultiLogs(ctx context.Context, kube kubernetes.Interface, req MultiLogsRequest, selector string, emit func(MultiLog), opts MultiOptions) error {
	if opts.retryDelay <= 0 {
		opts.retryDelay = time.Second
	}
	ctx, cancel := context.WithCancel(ctx)
	m := &multiStream{
		kube: kube, req: req, selector: selector, emit: emit, opts: opts, ctx: ctx,
		ends: make(chan sourceEnd), reopen: make(chan sourceKey), pods: map[types.UID]*corev1.Pod{}, runs: map[sourceKey]*sourceRun{},
	}
	defer func() {
		cancel()
		m.wg.Wait()
	}()

	version, err := m.list(true)
	if err != nil {
		return err
	}
	if !req.Follow {
		for m.active > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case end := <-m.ends:
				m.finish(end)
			}
		}
		return nil
	}
	return m.follow(version)
}

// list reads the matching pods, starts their new sources and forgets the
// pods that are gone. It returns the list's resourceVersion.
func (m *multiStream) list(initial bool) (string, error) {
	ctx, cancel := context.WithTimeout(m.ctx, listTimeout)
	defer cancel()
	list, err := m.kube.CoreV1().Pods(m.req.Namespace).List(ctx, metav1.ListOptions{LabelSelector: m.selector})
	if err != nil {
		return "", apierr.FromK8s(err)
	}
	seen := make(map[types.UID]bool, len(list.Items))
	// Name order: which sources fall over the cap does not depend on chance.
	slices.SortFunc(list.Items, func(a, b corev1.Pod) int { return strings.Compare(a.Name, b.Name) })
	for i := range list.Items {
		seen[list.Items[i].UID] = true
		m.update(&list.Items[i], initial)
	}
	for uid := range m.pods {
		if !seen[uid] {
			m.remove(uid)
		}
	}
	return list.ResourceVersion, nil
}

func (m *multiStream) follow(version string) error {
	delay := m.opts.retryDelay
	var events <-chan watch.Event
	var watcher watch.Interface
	var retry <-chan time.Time
	var started time.Time
	stop := func() {
		if watcher != nil {
			watcher.Stop()
			watcher, events = nil, nil
		}
	}
	defer stop()
	start := func() error {
		w, err := m.kube.CoreV1().Pods(m.req.Namespace).Watch(m.ctx, metav1.ListOptions{LabelSelector: m.selector, ResourceVersion: version})
		if err != nil {
			return apierr.FromK8s(err)
		}
		watcher, events, started = w, w.ResultChan(), time.Now()
		return nil
	}
	// again schedules a relist and a new watch.
	again := func() {
		stop()
		retry = time.After(delay)
		delay = min(2*delay, maxWatchRetry)
	}
	if err := start(); err != nil {
		if permanent(err) {
			return err
		}
		again()
	}
	for {
		select {
		case <-m.ctx.Done():
			return m.ctx.Err()
		case end := <-m.ends:
			m.finish(end)
		case key := <-m.reopen:
			m.resume(key)
		case <-retry:
			retry = nil
			v, err := m.list(false)
			if err == nil {
				version = v
				err = start()
			}
			if err != nil {
				if permanent(err) {
					return err
				}
				again()
			}
		case ev, ok := <-events:
			if !ok || ev.Type == watch.Error {
				if time.Since(started) > healthyWatch {
					delay = m.opts.retryDelay
				}
				again() // an expired or closed watch: list again
				continue
			}
			pod, isPod := ev.Object.(*corev1.Pod)
			if !isPod {
				continue
			}
			delay = m.opts.retryDelay
			version = pod.ResourceVersion
			switch ev.Type {
			case watch.Added, watch.Modified:
				m.update(pod, false)
			case watch.Deleted:
				m.remove(pod.UID)
			}
		}
	}
}

// permanent reports an error that listing again cannot fix.
func permanent(err error) bool {
	switch apierr.As(err).Code {
	case apierr.Forbidden, apierr.AuthExpired, apierr.Invalid:
		return true
	}
	return false
}

// update starts the sources of pod that have logs and are not yet known.
func (m *multiStream) update(pod *corev1.Pod, initial bool) {
	m.pods[pod.UID] = pod
	for _, statuses := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
		for _, st := range statuses {
			if m.req.Container != "" && st.Name != m.req.Container {
				continue
			}
			// A waiting container has logs only if it ran before. After the
			// start, wait for the new run rather than repeat the old one.
			started := st.State.Running != nil || st.State.Terminated != nil || (initial && st.RestartCount > 0)
			if !started {
				continue
			}
			key := sourceKey{pod: pod.UID, container: st.Name, restarts: st.RestartCount}
			run := m.runs[key]
			if run == nil {
				m.supersede(key)
				run = &sourceRun{source: pod.Name + "/" + st.Name, initial: initial}
				m.runs[key] = run
			}
			m.start(key, pod.Name, run)
		}
	}
}

// supersede drops the older runs of key's container that are not streaming:
// its log is the newest run's.
func (m *multiStream) supersede(key sourceKey) {
	for k, run := range m.runs {
		if k.pod != key.pod || k.container != key.container || k.restarts >= key.restarts || run.cancel != nil {
			continue
		}
		if run.waiting {
			m.active--
		}
		delete(m.runs, k)
	}
}

// start streams a new source unless the cap is full.
func (m *multiStream) start(key sourceKey, pod string, run *sourceRun) {
	if run.cancel != nil || run.waiting || run.done {
		return
	}
	if m.active >= MaxLogSources {
		if !run.skipped {
			run.skipped = true
			m.emit(MultiLog{Source: run.source, State: SourceSkipped})
		}
		return
	}
	m.active++
	run.skipped = false
	m.launch(key, pod, run)
}

// launch opens the stream of a run that holds a slot.
func (m *multiStream) launch(key sourceKey, pod string, run *sourceRun) {
	ctx, cancel := context.WithCancel(m.ctx)
	run.cancel, run.waiting = cancel, false
	m.emit(MultiLog{Source: run.source, State: SourceStreaming})
	req := LogsRequest{
		Namespace: m.req.Namespace, Pod: pod, Container: key.container,
		Follow: m.req.Follow, Timestamps: m.req.Timestamps || m.req.Follow,
	}
	resumed := run.at
	switch {
	case !resumed.last.IsZero():
		req.sinceTime = resumed.last
	case run.initial:
		req.TailLines, req.SinceSeconds = m.req.TailLines, m.req.SinceSeconds
	}
	opts := m.opts.Log
	if m.opts.open != nil {
		opts.open = func(ctx context.Context) (io.ReadCloser, error) { return m.opts.open(ctx, req) }
	}
	source := run.source
	at := resumed
	filter := func(lines []string) []string { return lines }
	if m.req.Follow { // only a followed stream is ever resumed
		filter = at.filter(resumed, m.req.Timestamps)
	}
	m.wg.Go(func() {
		defer cancel()
		got := false
		err := StreamLogs(ctx, m.kube, req, func(lines []string) {
			if lines = filter(lines); len(lines) > 0 {
				got = true
				m.emit(MultiLog{Source: source, Lines: lines})
			}
		}, opts)
		if ctx.Err() != nil {
			err = nil // cancelled: the pod is gone, or the session ends
		}
		select {
		case m.ends <- sourceEnd{key: key, err: err, at: at, got: got}:
		case <-m.ctx.Done():
		}
	})
}

// status is the latest reported status of key's run; nil once the pod is gone
// or the container has restarted.
func (m *multiStream) status(key sourceKey) *corev1.ContainerStatus {
	pod := m.pods[key.pod]
	if pod == nil {
		return nil
	}
	for _, statuses := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
		for i := range statuses {
			if statuses[i].Name == key.container && statuses[i].RestartCount == key.restarts {
				return &statuses[i]
			}
		}
	}
	return nil
}

// finish handles the end of a stream: a run that has more to read is reopened
// after a backoff, any other is complete.
func (m *multiStream) finish(end sourceEnd) {
	run := m.runs[end.key]
	run.cancel, run.at = nil, end.at
	if end.got {
		run.delay = 0
	}
	st := m.status(end.key)
	more := m.req.Follow && st != nil
	if end.err == nil {
		more = more && st.State.Running != nil
	} else if more {
		switch apierr.As(end.err).Code {
		case apierr.Forbidden, apierr.AuthExpired, apierr.NotFound:
			more = false
		default:
			// An ended container is only retried a few times.
			more = st.State.Running != nil || run.delay < maxWatchRetry
		}
	}
	if !more {
		m.complete(end.key, run, end.err)
		return
	}
	run.delay = min(max(2*run.delay, m.opts.retryDelay), maxWatchRetry)
	run.waiting = true
	msg := MultiLog{Source: run.source, State: SourceReconnecting}
	if end.err != nil {
		msg.Err = apierr.As(end.err)
	}
	m.emit(msg)
	time.AfterFunc(run.delay, func() {
		select {
		case m.reopen <- end.key:
		case <-m.ctx.Done():
		}
	})
}

// resume reopens a waiting run, unless it ended meanwhile.
func (m *multiStream) resume(key sourceKey) {
	run := m.runs[key]
	if run == nil || !run.waiting {
		return
	}
	if m.status(key) == nil {
		m.complete(key, run, nil)
		return
	}
	m.launch(key, m.pods[key.pod].Name, run)
}

// open reports whether another run of source still streams or will.
func (m *multiStream) open(key sourceKey, source string) bool {
	for k, run := range m.runs {
		if k != key && run.source == source && (run.cancel != nil || run.waiting || run.skipped) {
			return true
		}
	}
	return false
}

// report says how a run ended, unless its source lives on in another run.
func (m *multiStream) report(key sourceKey, source string, err error) {
	switch {
	case m.open(key, source):
	case err != nil:
		m.emit(MultiLog{Source: source, State: SourceError, Err: apierr.As(err)})
	default:
		m.emit(MultiLog{Source: source, State: SourceEnded})
	}
}

// complete records a source's end and gives its slot to a waiting one.
func (m *multiStream) complete(key sourceKey, run *sourceRun, err error) {
	m.active--
	run.done, run.waiting, run.cancel = true, false, nil
	m.report(key, run.source, err)
	if m.pods[key.pod] == nil {
		delete(m.runs, key)
	}
	waiting := slices.SortedFunc(maps.Keys(m.runs), func(a, b sourceKey) int {
		return strings.Compare(m.runs[a].source, m.runs[b].source)
	})
	for _, k := range waiting {
		if r := m.runs[k]; r.skipped && m.active < MaxLogSources {
			if pod := m.pods[k.pod]; pod != nil {
				m.start(k, pod.Name, r)
			}
		}
	}
}

// remove forgets a deleted pod. Its running streams get deletedDrain to
// deliver their last lines.
func (m *multiStream) remove(uid types.UID) {
	delete(m.pods, uid)
	for key, run := range m.runs {
		switch {
		case key.pod != uid:
		case run.cancel != nil:
			time.AfterFunc(deletedDrain, run.cancel)
		case run.waiting:
			m.complete(key, run, nil)
		default:
			if run.skipped {
				m.report(key, run.source, nil)
			}
			delete(m.runs, key)
		}
	}
}
