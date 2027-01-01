package ops

import (
	"cmp"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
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
	// previousTail bounds the log read of an ended run when the session set
	// no tail.
	previousTail = int64(500)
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

	// AuthFailure reports that the cluster rejected the credentials, or the
	// plugin that makes them failed. Listing and watching then stop: trying
	// again would run the plugin again.
	AuthFailure func(error) bool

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
	output  *gate         // of the running stream
	// superseded: a newer run streams; this one only drains its stream and
	// holds no slot.
	superseded bool
	// tailDue: the run ended before its log was read to the end.
	tailDue bool
}

// gate lets a stream forward its lines until it is shut. A stream whose
// request has not been answered when its run is superseded may still reach
// the new run, so it is shut; an answered one reads the old run's log.
type gate struct {
	mu          sync.Mutex
	established bool
	shut        bool
}

func (g *gate) forward(f func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.shut {
		f()
	}
}

// establish records the answer to the stream's request. It reports false if
// the gate was shut first.
func (g *gate) establish() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.established = !g.shut
	return g.established
}

// closeUnlessEstablished shuts the gate of a stream that has no answer yet.
func (g *gate) closeUnlessEstablished() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.shut = !g.established
	return g.shut
}

// cursor is where a stream got to: the last line's timestamp and how many
// lines carried it.
type cursor struct {
	last time.Time
	n    int
}

// fragment handles a line the stream did not end. It is shown, but the cursor
// stays before it, so that a resumed stream delivers the whole line again.
func (c *cursor) fragment(resumed cursor, keep bool, line string) (string, bool) {
	stamp, rest, ok := strings.Cut(line, " ")
	ts, err := time.Parse(time.RFC3339Nano, stamp)
	if !ok || err != nil {
		return line, true
	}
	if ts.Before(resumed.last) {
		return "", false
	}
	if !keep {
		line = rest
	}
	return line, true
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
	key   sourceKey
	err   error
	at    cursor
	got   bool // the stream delivered lines
	stale bool // not reopened: the name now stands for another run
}

// skippedRun is a run waiting for a slot.
type skippedRun struct {
	source string
	key    sourceKey
}

func (a skippedRun) compare(b skippedRun) int {
	return cmp.Or(
		strings.Compare(a.source, b.source),
		strings.Compare(string(a.key.pod), string(b.key.pod)),
		cmp.Compare(a.key.restarts, b.key.restarts),
	)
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
	// skipped holds the runs over the cap, in the order they get a slot.
	skipped []skippedRun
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
		return "", m.classify(err)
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
			return m.classify(err)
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
			if ok && ev.Type == watch.Error {
				if err := m.classify(apierrors.FromObject(ev.Object)); permanent(err) {
					return err
				}
			}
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

// classify converts the error of a list or a watch.
func (m *multiStream) classify(err error) error {
	if m.opts.AuthFailure != nil && m.opts.AuthFailure(err) {
		return apierr.New(apierr.AuthExpired, "%s", err.Error())
	}
	return apierr.FromK8s(err)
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

// supersede drops the older runs of key's container: its log is the newest
// run's. An established stream drains what is left of its own run. One still
// waiting for its answer is cancelled, as it may reach the new run, and what
// it or a waiting run had left to read is fetched from the previous log.
func (m *multiStream) supersede(key sourceKey) {
	for k, run := range m.runs {
		if k.pod != key.pod || k.container != key.container || k.restarts >= key.restarts || run.superseded {
			continue
		}
		tail := run.waiting || run.tailDue
		if run.cancel != nil {
			m.active--
			if !run.output.closeUnlessEstablished() {
				run.superseded = true
				// A dead container's log ends at once; this bounds a stream
				// that turns out to follow something else.
				time.AfterFunc(deletedDrain, run.cancel)
				continue
			}
			run.cancel()
			tail = true
		} else if run.waiting {
			m.active--
		}
		// The previous log is that of the run just before the newest only.
		if tail && k.restarts+1 == key.restarts {
			m.previous(k, run.source, run.initial, run.at)
		}
		m.forget(k, run)
	}
}

// previous reads once, from the point at, what is left of the log of key's
// run, which has been replaced by the next one.
func (m *multiStream) previous(key sourceKey, source string, initial bool, at cursor) {
	pod := m.pods[key.pod]
	if pod == nil {
		return
	}
	tail := previousTail
	if m.req.TailLines != nil {
		tail = *m.req.TailLines
	}
	req := LogsRequest{
		Namespace: m.req.Namespace, Pod: pod.Name, Container: key.container,
		Previous: true, Timestamps: true, TailLines: &tail, sinceTime: at.last,
	}
	if initial && at.last.IsZero() {
		req.SinceSeconds = m.req.SinceSeconds
	}
	opts := m.opts.Log
	if open := m.opts.open; open != nil {
		opts.open = func(ctx context.Context) (io.ReadCloser, error) { return open(ctx, req) }
	}
	resumed := at
	filter := at.filter(resumed, m.req.Timestamps)
	m.wg.Go(func() {
		ctx, cancel := context.WithTimeout(m.ctx, listTimeout)
		defer cancel()
		err := StreamLogs(ctx, m.kube, req, func(lines []string) {
			if lines = filter(lines); len(lines) > 0 {
				m.emit(MultiLog{Source: source, Lines: lines})
			}
		}, opts)
		// No previous log is no news; rejected credentials are.
		if err != nil && m.opts.AuthFailure != nil && m.opts.AuthFailure(err) {
			m.emit(MultiLog{Source: source, Err: apierr.As(err)})
		}
	})
}

// forget drops a run that will not stream any more.
func (m *multiStream) forget(key sourceKey, run *sourceRun) {
	m.unqueue(key, run)
	delete(m.runs, key)
}

// queue reports run as over the cap and lines it up for a slot.
func (m *multiStream) queue(key sourceKey, run *sourceRun) {
	if run.skipped {
		return
	}
	run.skipped = true
	entry := skippedRun{run.source, key}
	i, _ := slices.BinarySearchFunc(m.skipped, entry, skippedRun.compare)
	m.skipped = slices.Insert(m.skipped, i, entry)
	m.emit(MultiLog{Source: run.source, State: SourceSkipped})
}

func (m *multiStream) unqueue(key sourceKey, run *sourceRun) {
	if !run.skipped {
		return
	}
	run.skipped = false
	if i, found := slices.BinarySearchFunc(m.skipped, skippedRun{run.source, key}, skippedRun.compare); found {
		m.skipped = slices.Delete(m.skipped, i, i+1)
	}
}

// start streams a new source unless the cap is full.
func (m *multiStream) start(key sourceKey, pod string, run *sourceRun) {
	if run.cancel != nil || run.waiting || run.done {
		return
	}
	if m.active >= MaxLogSources {
		m.queue(key, run)
		return
	}
	m.active++
	m.unqueue(key, run)
	m.launch(key, pod, run, false)
}

// launch opens the stream of a run that holds a slot. A reopened one is only
// read if it still is the same run.
func (m *multiStream) launch(key sourceKey, pod string, run *sourceRun, reopen bool) {
	ctx, cancel := context.WithCancel(m.ctx)
	output := &gate{}
	run.cancel, run.waiting, run.output = cancel, false, output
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
	open := m.opts.open
	if open == nil {
		open = func(ctx context.Context, req LogsRequest) (io.ReadCloser, error) {
			return OpenLogReader(ctx, m.kube, req)
		}
	}
	stale := false
	opts.open = func(ctx context.Context) (io.ReadCloser, error) {
		r, err := open(ctx, req)
		if err != nil {
			return nil, err
		}
		if reopen {
			// Checked after opening, so that a restart in between is seen.
			same, err := m.sameRun(ctx, pod, key)
			if err != nil || !same {
				_ = r.Close()
				if err == nil {
					stale, err = true, errStaleRun
				}
				return nil, err
			}
		}
		if !output.establish() {
			_ = r.Close()
			return nil, context.Canceled
		}
		return r, nil
	}
	source := run.source
	at := resumed
	filter := func(lines []string) []string { return lines }
	got := false
	forward := func(lines []string) {
		if len(lines) == 0 {
			return
		}
		output.forward(func() {
			got = true
			m.emit(MultiLog{Source: source, Lines: lines})
		})
	}
	if m.req.Follow { // only a followed stream is ever resumed
		filter = at.filter(resumed, m.req.Timestamps)
		opts.fragment = func(line string) {
			if line, ok := at.fragment(resumed, m.req.Timestamps, line); ok {
				forward([]string{line})
			}
		}
	}
	m.wg.Go(func() {
		defer cancel()
		err := StreamLogs(ctx, m.kube, req, func(lines []string) { forward(filter(lines)) }, opts)
		if ctx.Err() != nil {
			err = nil // cancelled: the pod is gone, or the session ends
		}
		select {
		case m.ends <- sourceEnd{key: key, err: err, at: at, got: got, stale: stale}:
		case <-m.ctx.Done():
		}
	})
}

var errStaleRun = errors.New("the container restarted")

// sameRun reads whether pod still is the run of key.
func (m *multiStream) sameRun(ctx context.Context, pod string, key sourceKey) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	p, err := m.kube.CoreV1().Pods(m.req.Namespace).Get(ctx, pod, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return p.UID == key.pod && runStatus(p, key) != nil, nil
}

// status is the latest reported status of key's run; nil once the pod is gone
// or the container has restarted.
func (m *multiStream) status(key sourceKey) *corev1.ContainerStatus {
	if pod := m.pods[key.pod]; pod != nil {
		return runStatus(pod, key)
	}
	return nil
}

// runStatus is pod's status of key's container while it is in key's run.
func runStatus(pod *corev1.Pod, key sourceKey) *corev1.ContainerStatus {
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
	if run == nil {
		return // superseded and cancelled
	}
	if run.superseded {
		delete(m.runs, end.key)
		if end.err != nil { // the drain broke off
			m.previous(end.key, run.source, run.initial, end.at)
		}
		return
	}
	if end.stale {
		// The watch brings the new run, which fetches this one's tail.
		run.at, run.tailDue = end.at, true
		m.complete(end.key, run, nil)
		return
	}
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
		run.tailDue = st == nil && end.err != nil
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
		run.tailDue = true
		m.complete(key, run, nil)
		return
	}
	m.launch(key, m.pods[key.pod].Name, run, true)
}

// open reports whether another run of source still streams or will.
func (m *multiStream) open(key sourceKey, source string) bool {
	for k, run := range m.runs {
		if k != key && !run.superseded && run.source == source && (run.cancel != nil || run.waiting || run.skipped) {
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
	for i := 0; i < len(m.skipped) && m.active < MaxLogSources; {
		next := m.skipped[i].key
		if pod := m.pods[next.pod]; pod != nil {
			m.start(next, pod.Name, m.runs[next]) // takes it off the queue
		} else {
			i++ // of a pod that remove is forgetting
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
			skipped := run.skipped
			m.forget(key, run)
			if skipped {
				m.report(key, run.source, nil)
			}
		}
	}
}
