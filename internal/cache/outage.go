package cache

import (
	"errors"
	"sync"
	"time"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/utils/clock"

	"github.com/SeptBlast/spar/internal/cluster"
)

// An API server is unreachable after outageFailures consecutive failures
// spanning at least outageAfter, or after two failures spanning outageSlow
// (black-holed networks fail only once per dial timeout).
const (
	outageFailures = 3
	outageAfter    = 10 * time.Second
	outageSlow     = 45 * time.Second
)

// Outage counts one caller's consecutive unanswered requests: an informer's,
// or a port-forward's. It is safe for concurrent use.
type Outage struct {
	clock clock.PassiveClock

	mu       sync.Mutex
	since    time.Time
	failures int
}

// NewOutage returns an empty streak timed by clk.
func NewOutage(clk clock.PassiveClock) *Outage { return &Outage{clock: clk} }

// Observe records the outcome of a request and reports whether
// the failures have now lasted long enough; it then starts counting afresh.
// Any answer from the server, an error status included, ends the streak;
// credential failures are reported separately.
func (o *Outage) Observe(err error, execAuth bool) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	var answered k8serrors.APIStatus
	if err == nil || errors.As(err, &answered) || cluster.IsAuthError(err, execAuth) {
		o.failures = 0
		return false
	}
	now := o.clock.Now()
	if o.failures == 0 {
		o.since = now
	}
	o.failures++
	lasted := now.Sub(o.since)
	if (o.failures >= outageFailures && lasted >= outageAfter) || (o.failures >= 2 && lasted >= outageSlow) {
		o.failures = 0
		return true
	}
	return false
}
