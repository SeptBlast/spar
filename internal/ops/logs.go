package ops

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/clock"

	"github.com/SeptBlast/spar/internal/apierr"
)

const (
	maxLogLine         = 64 << 10
	maxBatchBytes      = 1 << 20 // line bytes per emitted batch
	truncatedSuffix    = "…[truncated]"
	defaultFlushPeriod = 50 * time.Millisecond
	defaultMaxBatch    = 500
)

// LogsRequest selects the pod container whose logs are streamed.
type LogsRequest struct {
	Cluster      string `json:"cluster"`
	Namespace    string `json:"namespace"`
	Pod          string `json:"pod"`
	Container    string `json:"container"`
	Follow       bool   `json:"follow"`
	Previous     bool   `json:"previous"`
	Timestamps   bool   `json:"timestamps"`
	TailLines    *int64 `json:"tailLines,omitempty"`
	SinceSeconds *int64 `json:"sinceSeconds,omitempty"`
	// sinceTime, when set, resumes a broken stream of a multi-pod session.
	sinceTime time.Time
}

// LogOptions tunes batching. Zero values select the defaults.
type LogOptions struct {
	FlushInterval time.Duration // default 50ms
	MaxBatch      int           // default 500
	Clock         clock.WithTicker

	// open overrides how the log stream is opened.
	open func(ctx context.Context) (io.ReadCloser, error)
	// fragment, when set, receives a line the stream did not end, after the
	// complete ones; otherwise it is emitted with them.
	fragment func(line string)
}

type logItem struct {
	line string
	// partial marks a line without its newline: the stream may have broken
	// in the middle of it.
	partial bool
	err     error
}

// OpenLogReader opens the log stream req names, for a caller that reads it
// itself.
func OpenLogReader(ctx context.Context, kube kubernetes.Interface, req LogsRequest) (io.ReadCloser, error) {
	var since *metav1.Time
	if !req.sinceTime.IsZero() {
		since = &metav1.Time{Time: req.sinceTime}
	}
	return kube.CoreV1().Pods(req.Namespace).GetLogs(req.Pod, &corev1.PodLogOptions{
		SinceTime:    since,
		Container:    req.Container,
		Follow:       req.Follow,
		Previous:     req.Previous,
		Timestamps:   req.Timestamps,
		TailLines:    req.TailLines,
		SinceSeconds: req.SinceSeconds,
	}).Stream(ctx)
}

// StreamLogs streams pod logs to emitLines in batches until EOF (nil),
// ctx cancellation (ctx.Err()), or an error. A batch holds at most
// opts.MaxBatch lines and maxBatchBytes of line bytes. Each emitted slice is
// fresh.
// Lines still pending in the current batch are dropped on ctx cancel.
func StreamLogs(ctx context.Context, kube kubernetes.Interface, req LogsRequest, emitLines func([]string), opts LogOptions) error {
	if opts.FlushInterval <= 0 {
		opts.FlushInterval = defaultFlushPeriod
	}
	if opts.MaxBatch <= 0 {
		opts.MaxBatch = defaultMaxBatch
	}
	if opts.Clock == nil {
		opts.Clock = clock.RealClock{}
	}
	open := opts.open
	if open == nil {
		open = func(ctx context.Context) (io.ReadCloser, error) { return OpenLogReader(ctx, kube, req) }
	}
	stream, err := open(ctx)
	if err != nil {
		return apierr.FromK8s(err)
	}

	done := make(chan struct{})
	items := make(chan logItem, opts.MaxBatch)
	go readLogLines(stream, items, done)
	defer func() {
		close(done)
		_ = stream.Close()
	}()

	ticker := opts.Clock.NewTicker(opts.FlushInterval)
	defer ticker.Stop()

	batch := make([]string, 0, opts.MaxBatch)
	batchBytes := 0
	flush := func() {
		if len(batch) == 0 {
			return
		}
		emitLines(batch)
		batch = make([]string, 0, opts.MaxBatch)
		batchBytes = 0
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C():
			flush()
		case it, ok := <-items:
			if !ok {
				flush()
				return nil
			}
			if it.err != nil {
				flush()
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return apierr.FromK8s(it.err)
			}
			if it.partial && opts.fragment != nil {
				flush()
				opts.fragment(it.line)
				continue
			}
			if batchBytes+len(it.line) > maxBatchBytes {
				flush()
			}
			batch = append(batch, it.line)
			batchBytes += len(it.line)
			if len(batch) >= opts.MaxBatch {
				flush()
			}
		}
	}
}

// readLogLines splits r into lines, truncating any line over maxLogLine, and
// sends them on out. It closes out on EOF; a read error is sent as the last item.
func readLogLines(r io.Reader, out chan<- logItem, done <-chan struct{}) {
	defer close(out)
	send := func(it logItem) bool {
		select {
		case out <- it:
			return true
		case <-done:
			return false
		}
	}
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, complete, err := readCappedLine(br)
		if line != nil {
			if !send(logItem{line: *line, partial: !complete}) {
				return
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				send(logItem{err: err})
			}
			return
		}
	}
}

// readCappedLine returns the next line (without \n or trailing \r). Lines
// longer than maxLogLine keep their first maxLogLine bytes plus a suffix; the
// remainder is discarded. complete reports that the line's newline was read:
// a line cut off by EOF or a failed read is returned with its error. A nil
// line with io.EOF means no more data.
func readCappedLine(br *bufio.Reader) (line *string, complete bool, err error) {
	var sb strings.Builder
	truncated := false
	read := false
	for {
		// Not ReadLine: it drops the error that cut a line short.
		chunk, err := br.ReadSlice('\n')
		read = read || len(chunk) > 0
		complete = err == nil
		if complete {
			chunk = bytes.TrimSuffix(chunk[:len(chunk)-1], []byte{'\r'})
		}
		if room := maxLogLine - sb.Len(); room > 0 {
			if len(chunk) > room {
				chunk = chunk[:room]
				truncated = true
			}
			sb.Write(chunk)
		} else if len(chunk) > 0 {
			truncated = true
		}
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
		case !read:
			return nil, false, err
		default:
			s := finishLine(&sb, truncated)
			return &s, complete, err
		}
	}
}

func finishLine(sb *strings.Builder, truncated bool) string {
	s := sb.String()
	if truncated {
		return trimPartialRune(s) + truncatedSuffix
	}
	return strings.TrimSuffix(s, "\r")
}

// trimPartialRune drops an incomplete multi-byte rune left at the end of s by a
// byte-count cut, so the result stays valid UTF-8.
func trimPartialRune(s string) string {
	i := len(s) - 1
	for back := 0; i > 0 && back < utf8.UTFMax-1 && !utf8.RuneStart(s[i]); back++ {
		i--
	}
	if i >= 0 && !utf8.FullRuneInString(s[i:]) {
		return s[:i]
	}
	return s
}
