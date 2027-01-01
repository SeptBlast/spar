package cluster

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"
	"k8s.io/utils/clock"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/event"
)

// State is the connection state of a cluster.
type State string

// Cluster connection states.
const (
	Connecting   State = "connecting"
	Ready        State = "ready"
	Degraded     State = "degraded"
	Unreachable  State = "unreachable"
	AuthExpired  State = "auth_expired"
	Disconnected State = "disconnected"
)

// Info is the UI-facing description of a cluster.
type Info struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Server           string `json:"server"`
	DefaultNamespace string `json:"defaultNamespace"`
	File             string `json:"file"`
	// Source is the configured kubeconfig file or folder the context came from.
	Source string `json:"source"`
	// Provider is DetectProvider's verdict: eks, gke, aks or generic.
	Provider string             `json:"provider"`
	State    State              `json:"state"`
	Message  string             `json:"message,omitempty"`
	Tags     config.ClusterTags `json:"tags"`
	Invalid  bool               `json:"invalid,omitempty"`
	// LastReadyAt is when the cluster was last Ready in this process
	// (RFC 3339); empty if it never was.
	LastReadyAt string `json:"lastReadyAt,omitempty"`
}

// Conn holds the clients for one connected cluster.
type Conn struct {
	ID       string
	REST     *rest.Config
	Dynamic  dynamic.Interface
	Kube     kubernetes.Interface
	Metadata metadata.Interface
	// ExecAuth is true when the context's user runs an exec/auth-provider
	// credential plugin; see IsAuthError.
	ExecAuth bool

	// retained is 0 or 1, accessed atomically (a plain integer keeps Conn
	// copyable).
	retained uint32
}

// Retained reports that the cluster is unreachable but keeps this connection:
// Get hides it, yet informers built on it stay valid and a successful
// reconnect resumes on it.
func (c *Conn) Retained() bool { return atomic.LoadUint32(&c.retained) != 0 }

func (c *Conn) setRetained(on bool) {
	var v uint32
	if on {
		v = 1
	}
	atomic.StoreUint32(&c.retained, v)
}

// ManagerOptions tunes a Manager. Zero values select defaults.
type ManagerOptions struct {
	ProbeTimeout time.Duration // default 5s
	BackoffMin   time.Duration // default 1s
	BackoffMax   time.Duration // default 60s
	Clock        clock.Clock   // default real clock
	// Connector builds a Conn for a context. When nil the manager builds real
	// clients and probes /version; when set the probe is skipped.
	Connector func(Context) (*Conn, error)
	// WrapTransport, when set, wraps the HTTP transport of every client the
	// manager builds (diagnostics only).
	WrapTransport func(http.RoundTripper) http.RoundTripper
}

type flight struct {
	done   chan struct{}
	conn   *Conn
	err    error
	cancel context.CancelFunc // ends the dial
	// superseded is why the attempt's result no longer counts. Guarded by
	// Manager.mu.
	superseded *apierr.Error
}

type entry struct {
	ctx         Context
	state       State
	message     string
	invalid     bool
	conn        *Conn
	flight      *flight
	cancelRetry func()
	backoff     time.Duration
	delays      []time.Duration // scheduled retry delays, for tests
	// everReady is set once the cluster has been Ready in this process.
	// Only such a cluster (a dropped live connection) is retried in the
	// background; a first connect that fails waits for the user.
	everReady bool
	lastReady time.Time
}

// retainedLocked reports whether conn is kept from before an outage (see
// Conn.Retained). Callers hold the manager mutex.
func (e *entry) retainedLocked() bool { return e.conn != nil && e.conn.Retained() }

// setConnLocked replaces the connection, ending any retention of the current
// one. Callers hold the manager mutex.
func (e *entry) setConnLocked(c *Conn) {
	if e.conn != nil {
		e.conn.setRetained(false)
	}
	e.conn = c
}

// autoRetryLocked reports whether a failed connect of e may be retried in
// the background. Spar never contacts a cluster or runs its credential
// plugin without a user action, so: never for exec/auth-provider contexts
// (a retry would re-run the plugin, which may open a browser login), never
// for a cluster that was not Ready before, and only when Unreachable.
// Callers hold m.mu.
func (e *entry) autoRetryLocked(st State) bool {
	return st == Unreachable && e.everReady && !e.ctx.ExecAuth
}

// Manager owns connections to every configured cluster.
type Manager struct {
	cfg     *config.Config
	sources []string
	emit    event.Emitter
	opts    ManagerOptions

	ctx    context.Context
	cancel context.CancelFunc

	// editMu serialises kubeconfig read-modify-write edits so concurrent
	// saves cannot drop each other's changes. Taken before mu.
	editMu sync.Mutex

	mu      sync.Mutex
	entries map[string]*entry
	order   []string
	closed  bool
	// known holds the files (absolute paths) that have had contexts while
	// Spar ran; they stay editable if they break, so they can be repaired.
	// Guarded by mu.
	known map[string]bool
	// onDisconnect hooks run, outside mu, after a connection is dropped by
	// MarkAuthExpired, MarkUnreachable (exec contexts), Connect or a reload.
	// Guarded by mu.
	onDisconnect []func(id string, conn *Conn)
	// onConnect hooks run, outside mu, after every successful connect,
	// the manager's own retries included.
	onConnect []func(id string, conn *Conn)

	// rewatch asks a running Watch to restart on the current sources.
	rewatch chan struct{}

	debounce    time.Duration // watcher debounce; zero means watchDebounce
	reloadCount atomic.Int64  // watcher-triggered reloads, for tests
	// newWatcher creates the kubeconfig watcher; tests replace it.
	newWatcher func() (fileWatcher, error)
}

// NewManager loads contexts from sources and returns a Manager with every
// cluster Disconnected.
func NewManager(cfg *config.Config, sources []string, emit event.Emitter, opts ManagerOptions) *Manager {
	if opts.ProbeTimeout <= 0 {
		opts.ProbeTimeout = 5 * time.Second
	}
	if opts.BackoffMin <= 0 {
		opts.BackoffMin = time.Second
	}
	if opts.BackoffMax <= 0 {
		opts.BackoffMax = 60 * time.Second
	}
	if opts.Clock == nil {
		opts.Clock = clock.RealClock{}
	}
	if emit == nil {
		emit = func(event.Event) {}
	}
	if cfg == nil {
		cfg = &config.Config{}
	}
	m := &Manager{cfg: cfg, sources: sources, emit: emit, opts: opts, entries: map[string]*entry{}, known: map[string]bool{}, rewatch: make(chan struct{}, 1), newWatcher: newFSWatcher}
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.reload(false)
	return m
}

// infoLocked snapshots e. Callers hold m.mu.
func (m *Manager) infoLocked(e *entry) Info {
	info := Info{
		ID: e.ctx.ID, Name: e.ctx.Name, Server: e.ctx.Server,
		DefaultNamespace: e.ctx.Namespace, File: absPath(e.ctx.File), Source: e.ctx.Source,
		Provider: DetectProviderFor(e.ctx),
		State:    e.state, Message: e.message,
		Tags: m.tagsLocked(e), Invalid: e.invalid,
	}
	if !e.lastReady.IsZero() {
		info.LastReadyAt = e.lastReady.UTC().Format(time.RFC3339)
	}
	return info
}

// tagsLocked returns e's guard tags: the entry stored under its ID, only if
// that entry is bound to e's context. Callers hold m.mu.
func (m *Manager) tagsLocked(e *entry) config.ClusterTags {
	t := m.cfg.Tags(e.ctx.ID)
	if (contextRef{t.File, t.Context}) != refOf(e.ctx) {
		return config.ClusterTags{}
	}
	return t.Unbound()
}

// bindTagsLocked re-keys the stored tags to the current cluster IDs. Callers
// hold m.mu.
func (m *Manager) bindTagsLocked() {
	if len(m.cfg.Clusters) > 0 {
		m.cfg.Clusters = m.rekeyLocked(m.cfg.Clusters)
	}
}

// rekeyLocked returns tags keyed by the current cluster IDs. A bound entry
// moves to the ID its context has now; an unbound one is bound to the context
// holding its ID. An entry whose context is not loaded is kept, out of the
// way of any context that now has its key. Callers hold m.mu.
func (m *Manager) rekeyLocked(tags map[string]config.ClusterTags) map[string]config.ClusterTags {
	idOf := make(map[contextRef]string, len(m.entries))
	for id, e := range m.entries {
		idOf[refOf(e.ctx)] = id
	}
	next := make(map[string]config.ClusterTags, len(tags))
	var rest []string
	for _, k := range slices.Sorted(maps.Keys(tags)) {
		t := tags[k]
		id, loaded := idOf[contextRef{t.File, t.Context}]
		if _, dup := next[id]; !loaded || (dup && k != id) {
			rest = append(rest, k)
			continue
		}
		next[id] = t
	}
	for _, k := range rest {
		t := tags[k]
		if e := m.entries[k]; e != nil && t.Context == "" {
			if _, taken := next[k]; !taken {
				r := refOf(e.ctx)
				t.File, t.Context = r.file, r.name
				next[k] = t
				continue
			}
		}
		free := k
		for i := 1; ; i++ {
			if _, taken := next[free]; !taken && m.entries[free] == nil {
				break
			}
			free = fmt.Sprintf("unbound/%d/%s", i, k)
		}
		next[free] = t
	}
	return next
}

// oneEachLocked returns tags with one entry per context, bound files absolute
// and clean: of several, the one under the context's current cluster ID, else
// the first by key that was written so. The others are leftovers that no
// context takes. Callers hold m.mu.
func (m *Manager) oneEachLocked(tags map[string]config.ClusterTags) map[string]config.ClusterTags {
	idOf := make(map[contextRef]string, len(m.entries))
	for id, e := range m.entries {
		idOf[refOf(e.ctx)] = id
	}
	type pick struct {
		key   string
		exact bool
	}
	ref := func(t config.ClusterTags) contextRef { return contextRef{absPath(t.File), t.Context} }
	picks := make(map[contextRef]pick, len(tags))
	for _, k := range slices.Sorted(maps.Keys(tags)) {
		t := tags[k]
		if t.Context == "" {
			continue
		}
		r := ref(t)
		exact := t.File == r.file
		if cur, ok := picks[r]; !ok || k == idOf[r] || cur.key != idOf[r] && exact && !cur.exact {
			picks[r] = pick{k, exact}
		}
	}
	out := make(map[string]config.ClusterTags, len(tags))
	for k, t := range tags {
		if t.Context != "" {
			r := ref(t)
			if picks[r].key != k {
				continue
			}
			t.File = r.file
		}
		out[k] = t
	}
	return out
}

// keyBase is the key an "unbound/<n>/<key>" leftover was stored under.
func keyBase(key string) string {
	for {
		rest, ok := strings.CutPrefix(key, "unbound/")
		if !ok {
			return key
		}
		_, base, ok := strings.Cut(rest, "/")
		if !ok {
			return key
		}
		key = base
	}
}

// storedAsLocked reports whether t is the settings of an entry stored under
// key or a leftover of it. Callers hold m.mu.
func (m *Manager) storedAsLocked(key string, t config.ClusterTags) bool {
	for k, old := range m.cfg.Clusters {
		if keyBase(k) == keyBase(key) && old.Unbound().Equal(t) {
			return true
		}
	}
	return false
}

// placeLocked returns where UpdateConfig stores submitted, tags keyed by the
// cluster IDs a caller read, which may have moved since. An entry goes with
// the context it is bound to; two for one context are refused. One without a
// binding that is unchanged is a copy of a stored entry, which stays as it is:
// it must not follow its key to a context that came later. A changed one takes
// the binding of the stored entry under its key, else of the context holding
// its key. A stored entry whose context submitted does not name is kept: the
// caller never saw it. Callers hold m.mu.
func (m *Manager) placeLocked(submitted map[string]config.ClusterTags) (map[string]config.ClusterTags, error) {
	all := make(map[string]config.ClusterTags, len(submitted))
	named := make(map[contextRef]bool, len(submitted))
	for _, id := range slices.Sorted(maps.Keys(submitted)) {
		t := submitted[id]
		switch {
		case t.Context != "":
			t.File = absPath(t.File)
		case m.storedAsLocked(id, t):
			continue
		default:
			if old := m.cfg.Clusters[id]; old.Context != "" {
				t.File, t.Context = old.File, old.Context
			} else if e := m.entries[id]; e != nil {
				r := refOf(e.ctx)
				t.File, t.Context = r.file, r.name
			}
		}
		if ref := (contextRef{t.File, t.Context}); t.Context != "" {
			if named[ref] {
				return nil, apierr.New(apierr.Invalid, "two entries are for context %q of %s", t.Context, t.File)
			}
			named[ref] = true
		}
		all[id] = t
	}
	stored := m.oneEachLocked(m.cfg.Clusters)
	for _, k := range slices.Sorted(maps.Keys(stored)) {
		t := stored[k]
		if t.Context != "" && named[contextRef{t.File, t.Context}] {
			continue
		}
		if t.Context == "" {
			// An entry without a binding is known by its key alone.
			if _, sent := submitted[k]; sent {
				if _, placed := all[k]; placed {
					continue
				}
			}
		}
		key := k
		for i := 1; ; i++ {
			if _, taken := all[key]; !taken {
				break
			}
			key = fmt.Sprintf("unbound/%d/%s", i, k)
		}
		all[key] = t
	}
	return m.rekeyLocked(all), nil
}

// PlaceTags returns the stored tags and where UpdateConfig would store
// submitted (see placeLocked), both as of one moment, with their bindings and
// one entry per context, so a caller can compare them context by context.
func (m *Manager) PlaceTags(submitted map[string]config.ClusterTags) (stored, placed map[string]config.ClusterTags, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	placed, err = m.placeLocked(submitted)
	if err != nil {
		return nil, nil, err
	}
	clone := func(t map[string]config.ClusterTags) map[string]config.ClusterTags {
		return (&config.Config{Clusters: t}).Clone().Clusters
	}
	return clone(m.oneEachLocked(m.cfg.Clusters)), clone(placed), nil
}

// BoundTags returns a copy of the stored tags, keyed by cluster ID, with the
// binding of each and one entry per context.
func (m *Manager) BoundTags() map[string]config.ClusterTags {
	m.mu.Lock()
	defer m.mu.Unlock()
	return (&config.Config{Clusters: m.oneEachLocked(m.cfg.Clusters)}).Clone().Clusters
}

// Bound returns the tags of a cluster with the binding of the context holding
// id, for SetTags to write back, and false when id is unknown.
func (m *Manager) Bound(id string) (config.ClusterTags, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entries[id]
	if e == nil {
		return config.ClusterTags{}, false
	}
	t, r := m.tagsLocked(e), refOf(e.ctx)
	t.File, t.Context = r.file, r.name
	return t, true
}

// Tags returns the guard tags of a cluster, read under the manager lock.
// Unknown IDs have none.
func (m *Manager) Tags(id string) config.ClusterTags {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.entries[id]; e != nil {
		return m.tagsLocked(e)
	}
	return config.ClusterTags{}
}

// SetTags records t for the known cluster id under the manager lock, calls
// persist (when non-nil) with the updated config while still holding it and
// rolls the change back if persist fails. It returns the updated Info and
// false when id is unknown. A t that carries a binding is refused as a
// conflict when id holds another context by now. This is the only writer of the config's cluster
// tags once a Manager owns it.
func (m *Manager) SetTags(id string, t config.ClusterTags, persist func(*config.Config) error) (Info, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entries[id]
	if e == nil {
		return Info{}, false, nil
	}
	prev, had := m.cfg.Clusters[id]
	r := refOf(e.ctx)
	if t.Context != "" && (contextRef{t.File, t.Context}) != r {
		return Info{}, true, apierr.New(apierr.Conflict, "The cluster changed: try again")
	}
	t.File, t.Context = r.file, r.name
	m.cfg.SetTags(id, t)
	if persist != nil {
		if err := persist(m.cfg); err != nil {
			if had {
				m.cfg.Clusters[id] = prev
			} else {
				delete(m.cfg.Clusters, id)
			}
			return Info{}, true, err
		}
	}
	return m.infoLocked(e), true, nil
}

// BindTags adds the guards of tags to the entry bound to the context named
// contextName in the kubeconfig file (as in Info.File), whether or not that
// context is loaded yet: called before a write that introduces it, the reload
// that loads it already applies them. Guards are only ever added; a colour is
// taken only where the entry has none. When nothing changes, persist is not
// called. Otherwise persist (when non-nil) runs under the manager lock and a
// failure rolls the change back. A loaded context whose tags changed gets a
// cluster-state event.
func (m *Manager) BindTags(file, contextName string, tags config.ClusterTags, persist func(*config.Config) error) error {
	ref := contextRef{file: absPath(file), name: contextName}
	m.mu.Lock()
	var loaded *entry
	for _, e := range m.entries {
		if refOf(e.ctx) == ref {
			loaded = e
			break
		}
	}
	key := ""
	if loaded != nil {
		key = loaded.ctx.ID
	}
	// Leftovers of the context are not in effect: write none of them.
	for k, t := range m.oneEachLocked(m.cfg.Clusters) {
		if (contextRef{t.File, t.Context}) == ref {
			key = k
			break
		}
	}
	if key == "" {
		// Not loaded: keep it under a key no cluster has; the reload that
		// loads the context re-keys it.
		for i := 1; ; i++ {
			key = fmt.Sprintf("unbound/%d/%s", i, contextName)
			if _, taken := m.cfg.Clusters[key]; !taken && m.entries[key] == nil {
				break
			}
		}
	}
	old := m.cfg.Clusters[key]
	if (contextRef{old.File, old.Context}) != ref {
		old = config.ClusterTags{File: ref.file, Context: ref.name}
	}
	next := old
	next.Production = old.Production || tags.Production
	next.ReadOnly = old.ReadOnly || tags.ReadOnly
	next.RestrictAI(tags)
	if next.Color == "" {
		next.Color = tags.Color
	}
	if next.Equal(old) {
		m.mu.Unlock()
		return nil
	}
	prev := maps.Clone(m.cfg.Clusters)
	m.cfg.SetTags(key, next)
	if persist != nil {
		if err := persist(m.cfg); err != nil {
			m.cfg.Clusters = prev
			m.mu.Unlock()
			return err
		}
	}
	var out []Info
	if loaded != nil {
		out = append(out, m.infoLocked(loaded))
	}
	m.mu.Unlock()
	m.send(out...)
	return nil
}

// Hotbar returns a copy of the pinned cluster IDs, read under the manager
// lock. It may name clusters that no longer exist; the UI hides those.
func (m *Manager) Hotbar() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.cfg.Hotbar...)
}

// SetHotbar replaces the pinned cluster IDs (empty and duplicate IDs
// dropped, first occurrence wins) under the manager lock, calls persist
// (when non-nil) with the updated config while still holding it and rolls
// the change back if persist fails. Unknown IDs are kept so a context that
// is temporarily missing keeps its slot. This is the only writer of the
// config's hotbar once a Manager owns it.
func (m *Manager) SetHotbar(ids []string, persist func(*config.Config) error) error {
	next := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		next = append(next, id)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	prev := m.cfg.Hotbar
	m.cfg.Hotbar = next
	if persist != nil {
		if err := persist(m.cfg); err != nil {
			m.cfg.Hotbar = prev
			return err
		}
	}
	return nil
}

// SetAI replaces the AI settings, calling persist (when non-nil) under the
// manager lock and rolling back if it fails.
func (m *Manager) SetAI(ai config.AI, persist func(*config.Config) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	prev := m.cfg.AI
	m.cfg.AI = ai.Clone()
	if persist != nil {
		if err := persist(m.cfg); err != nil {
			m.cfg.AI = prev
			return err
		}
	}
	return nil
}

// Config returns a copy of the configuration, read under the manager lock.
// Its Clusters are keyed by current cluster ID and carry no bindings.
func (m *Manager) Config() *config.Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.cfg.Clone()
	for id, t := range out.Clusters {
		out.Clusters[id] = t.Unbound()
	}
	return out
}

// UpdateConfig replaces the configuration under the manager lock after
// persist (when non-nil) accepts next; on a persist error the old one stays.
// Callers apply side effects (sources, informer grace) themselves.
//
// next.Clusters is keyed by the cluster IDs the caller read; each entry is
// stored with its context, whatever ID that has now (see placeLocked). Only
// leftover entries of a context that has one in effect are removed.
func (m *Manager) UpdateConfig(next *config.Config, persist func(*config.Config) error) error {
	next = next.Clone()
	m.mu.Lock()
	defer m.mu.Unlock()
	placed, err := m.placeLocked(next.Clusters)
	if err != nil {
		return err
	}
	next.Clusters = placed
	if persist != nil {
		if err := persist(next); err != nil {
			return err
		}
	}
	m.cfg = next
	return nil
}

func (m *Manager) send(infos ...Info) {
	for i := range infos {
		info := infos[i]
		m.emit(event.Event{Type: "cluster-state", Cluster: &info})
	}
}

// List returns every known cluster in source order.
func (m *Manager) List() []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Info, 0, len(m.order))
	for _, id := range m.order {
		out = append(out, m.infoLocked(m.entries[id]))
	}
	return out
}

// Has reports whether id is a known cluster.
func (m *Manager) Has(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.entries[id] != nil
}

// Get returns the live connection for id when it is Ready or Degraded.
func (m *Manager) Get(id string) (*Conn, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entries[id]
	if e == nil || e.conn == nil || (e.state != Ready && e.state != Degraded) {
		return nil, false
	}
	return e.conn, true
}

// MarkDegraded flags a Ready cluster as degraded with msg.
func (m *Manager) MarkDegraded(id, msg string) {
	m.mu.Lock()
	e := m.entries[id]
	if e == nil || e.state != Ready {
		m.mu.Unlock()
		return
	}
	e.state, e.message = Degraded, msg
	info := m.infoLocked(e)
	m.mu.Unlock()
	m.send(info)
}

// OnConnect registers fn to run after a cluster becomes Ready: Connect, or a
// background retry, succeeded. Hooks run outside the manager lock.
func (m *Manager) OnConnect(fn func(id string, conn *Conn)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onConnect = append(m.onConnect, fn)
}

// OnDisconnect registers fn to run after a live connection is dropped
// because its credentials were rejected (MarkAuthExpired), because a reload
// replaced or removed its context, or because Connect on a still-connected
// (Degraded) cluster replaced or lost it; conn is the connection that was dropped.
// fn runs on the caller's goroutine with no manager lock held, so it may call into the
// informer cache and hub (lock order: cache.Manager.mu -> cluster.Manager.mu).
func (m *Manager) OnDisconnect(fn func(id string, conn *Conn)) {
	m.mu.Lock()
	m.onDisconnect = append(m.onDisconnect, fn)
	m.mu.Unlock()
}

// MarkAuthExpired moves a live (Ready or Degraded) or unreachable cluster to
// AuthExpired with msg: it cancels any retry timer, drops the cached Conn so
// Get reports false, emits cluster-state and then runs the OnDisconnect hooks.
// It does nothing for a cluster that is unknown or has no connection, so
// repeated reports of one expiry are harmless. conn is the connection the
// failure was observed on: the call is a no-op unless it is still the
// cluster's current one (compared under the manager lock), so a late report
// from before a reconnect cannot expire the new connection. Reconnecting
// stays an explicit user action (Connect).
func (m *Manager) MarkAuthExpired(id string, conn *Conn, msg string) {
	m.mu.Lock()
	e := m.entries[id]
	if m.closed || e == nil || conn == nil || e.conn != conn || (e.state != Ready && e.state != Degraded && !e.retainedLocked()) {
		m.mu.Unlock()
		return
	}
	e.setConnLocked(nil)
	var out []Info
	// While a reconnect is dialling, its result decides the state.
	if e.state != Connecting {
		if e.state != Unreachable {
			e.lastReady = m.opts.Clock.Now()
		}
		e.stopRetryLocked()
		e.state, e.message = AuthExpired, msg
		out = append(out, m.infoLocked(e))
	}
	hooks := append([]func(string, *Conn){}, m.onDisconnect...)
	m.mu.Unlock()
	m.send(out...)
	for _, h := range hooks {
		h(id, conn)
	}
}

// MarkUnreachable moves a live (Ready or Degraded) cluster to Unreachable with
// msg after sustained network failures on conn; like MarkAuthExpired it is a
// no-op unless conn is still current. Get then reports false and the usual
// retry rules apply. conn and its informers are kept, so cached rows stay and
// a successful reconnect resumes on them. For an exec/auth-provider context
// the connection is dropped and the OnDisconnect hooks run instead: an
// informer retrying on its own could re-run the credential plugin.
func (m *Manager) MarkUnreachable(id string, conn *Conn, msg string) {
	m.mu.Lock()
	e := m.entries[id]
	if m.closed || e == nil || conn == nil || e.conn != conn || (e.state != Ready && e.state != Degraded) {
		m.mu.Unlock()
		return
	}
	e.state, e.message = Unreachable, msg
	e.lastReady = m.opts.Clock.Now()
	var hooks []func(string, *Conn)
	if e.ctx.ExecAuth {
		e.setConnLocked(nil)
		hooks = append(hooks, m.onDisconnect...)
	} else {
		conn.setRetained(true)
	}
	if e.autoRetryLocked(Unreachable) {
		m.scheduleRetryLocked(e)
	}
	info := m.infoLocked(e)
	m.mu.Unlock()
	m.send(info)
	for _, h := range hooks {
		h(id, conn)
	}
}

// Disconnect is the user ending a cluster's connection: it cancels any retry
// and any connect in flight (whose Connect calls fail), drops the cached Conn,
// sets Disconnected and emits cluster-state. It returns the dropped connection
// (nil when there was none) and false when id is unknown. Unlike
// MarkAuthExpired it runs no OnDisconnect hooks: the caller (Core) releases
// the cluster's informers and subscriptions itself, with a "disconnected"
// reason. Never dials.
func (m *Manager) Disconnect(id string) (*Conn, bool) {
	m.mu.Lock()
	e := m.entries[id]
	if m.closed || e == nil {
		m.mu.Unlock()
		return nil, e != nil
	}
	conn := e.conn
	e.stopRetryLocked()
	e.abortFlightLocked(apierr.New(apierr.Unreachable, "cluster %q was disconnected", id))
	changed := e.state != Disconnected
	e.setConnLocked(nil)
	e.state, e.message = Disconnected, ""
	info := m.infoLocked(e)
	m.mu.Unlock()
	if changed {
		m.send(info)
	}
	return conn, true
}

// abortFlightLocked cancels a connect in flight; its callers get err (nil
// selects a default). Callers hold the manager mutex.
func (e *entry) abortFlightLocked(err *apierr.Error) {
	if f := e.flight; f != nil {
		f.superseded = err
		f.cancel()
		e.flight = nil
	}
}

// Connect establishes (or returns) the connection for id. Concurrent calls
// for one cluster share a single attempt. A new attempt on a still-connected
// cluster runs the OnDisconnect hooks for the connection it replaces or, on
// failure, loses; an unreachable cluster instead resumes on the connection it
// kept. Failures are *apierr.Error whose code is "unreachable" or
// "auth_expired"; an attempt overtaken by Disconnect or a reload fails with
// "unreachable".
func (m *Manager) Connect(ctx context.Context, id string) (*Conn, error) {
	return m.connect(ctx, id, nil)
}

// connect is Connect; a background retry passes its stop channel, which is
// closed (under mu) when the retry has been cancelled.
func (m *Manager) connect(ctx context.Context, id string, retry <-chan struct{}) (*Conn, error) {
	m.mu.Lock()
	select {
	case <-retry:
		m.mu.Unlock()
		return nil, apierr.New(apierr.Unreachable, "retry of cluster %q cancelled", id)
	default:
	}
	e := m.entries[id]
	switch {
	case e == nil:
		m.mu.Unlock()
		return nil, apierr.New(apierr.NotFound, "cluster %q not found", id)
	case m.closed:
		m.mu.Unlock()
		return nil, apierr.New(apierr.Internal, "manager closed")
	case e.state == Ready && e.conn != nil:
		c := e.conn
		m.mu.Unlock()
		return c, nil
	case e.flight != nil:
		f := e.flight
		m.mu.Unlock()
		select {
		case <-f.done:
			return f.conn, f.err
		case <-ctx.Done():
			return nil, apierr.New(apierr.Unreachable, "%v", ctx.Err())
		}
	}
	dialCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	f := &flight{done: make(chan struct{}), cancel: cancel}
	e.flight = f
	e.stopRetryLocked()
	e.state, e.message = Connecting, ""
	target := e.ctx
	info := m.infoLocked(e)
	m.mu.Unlock()
	m.send(info)

	conn, err := m.dialBounded(dialCtx, target)

	m.mu.Lock()
	var out []Info
	var replaced *Conn
	var hooks, ready []func(string, *Conn)
	drop := func() {
		if e.conn != nil {
			replaced = e.conn
			hooks = append(hooks, m.onDisconnect...)
		}
		e.setConnLocked(nil)
	}
	switch {
	case m.closed:
		f.err = apierr.New(apierr.Internal, "manager closed")
	case m.entries[id] != e || e.flight != f:
		if f.superseded == nil {
			f.superseded = apierr.New(apierr.Unreachable, "cluster %q was disconnected or changed while connecting", id)
		}
		f.err = f.superseded
	case err == nil:
		e.flight = nil
		if e.retainedLocked() {
			// Resume on the connection the informers were built on.
			e.conn.setRetained(false)
		} else {
			drop()
			e.conn = conn
		}
		f.conn = e.conn
		ready = append(ready, m.onConnect...)
		e.state, e.message = Ready, ""
		e.backoff, e.delays, e.everReady = 0, nil, true
		e.lastReady = m.opts.Clock.Now()
		out = append(out, m.infoLocked(e))
	default:
		e.flight = nil
		st, msg := classifyFor(target, err)
		if !e.retainedLocked() || st != Unreachable {
			drop()
		}
		e.state, e.message = st, msg
		f.err = apierr.New(apierr.Code(st), "%s", msg)
		if e.autoRetryLocked(st) {
			m.scheduleRetryLocked(e)
		}
		out = append(out, m.infoLocked(e))
	}
	m.mu.Unlock()
	close(f.done)
	m.send(out...)
	for _, h := range hooks {
		h(id, replaced)
	}
	for _, h := range ready {
		h(id, f.conn)
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.conn, nil
}

// errDialTimeout marks dialBounded's own timeout.
var errDialTimeout = errors.New("timed out")

// classifyFor is classify, except that for an exec/auth-provider context a
// dial timeout is AuthExpired: the plugin is most likely waiting for an
// interactive login, which Spar must not keep re-triggering.
func classifyFor(c Context, err error) (State, string) {
	if c.ExecAuth && errors.Is(err, errDialTimeout) {
		return AuthExpired, err.Error()
	}
	return classify(err)
}

// dialBounded runs dial under an outer ProbeTimeout. Exec credential plugins
// run synchronously inside client-go and ignore contexts, so the bound is
// enforced here; an abandoned dial finishes on its own and its result is
// discarded.
func (m *Manager) dialBounded(ctx context.Context, c Context) (*Conn, error) {
	type result struct {
		conn *Conn
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		conn, err := m.dial(ctx, c)
		ch <- result{conn, err}
	}()
	t := m.opts.Clock.NewTimer(m.opts.ProbeTimeout)
	defer t.Stop()
	select {
	case r := <-ch:
		return r.conn, r.err
	case <-t.C():
		return nil, fmt.Errorf("%w after %s (credential plugin or API server not responding)", errDialTimeout, m.opts.ProbeTimeout)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (m *Manager) dial(ctx context.Context, c Context) (*Conn, error) {
	if m.opts.Connector != nil {
		conn, err := m.opts.Connector(c)
		if conn != nil && conn.ID == "" {
			conn.ID = c.ID
		}
		if conn != nil {
			conn.ExecAuth = c.ExecAuth
		}
		return conn, err
	}
	rc, err := RESTConfigFor(c)
	if err != nil {
		return nil, err
	}
	if m.opts.WrapTransport != nil {
		rc.Wrap(m.opts.WrapTransport)
	}
	dyn, err := dynamic.NewForConfig(rc)
	if err != nil {
		return nil, err
	}
	kube, err := kubernetes.NewForConfig(rc)
	if err != nil {
		return nil, err
	}
	meta, err := metadata.NewForConfig(rc)
	if err != nil {
		return nil, err
	}
	if err := probe(ctx, rc, m.opts.ProbeTimeout); err != nil {
		return nil, err
	}
	return &Conn{ID: c.ID, REST: rc, Dynamic: dyn, Kube: kube, Metadata: meta, ExecAuth: c.ExecAuth}, nil
}

// scheduleRetryLocked arms the next backoff retry for e. Callers hold m.mu.
func (m *Manager) scheduleRetryLocked(e *entry) {
	d := e.backoff
	if d <= 0 {
		d = m.opts.BackoffMin
	}
	e.delays = append(e.delays, d)
	e.backoff = min(d*2, m.opts.BackoffMax)
	id := e.ctx.ID
	t := m.opts.Clock.NewTimer(d)
	stop := make(chan struct{})
	e.cancelRetry = func() { t.Stop(); close(stop) }
	go func() {
		select {
		case <-t.C():
			_, _ = m.connect(m.ctx, id, stop)
		case <-stop:
		}
	}()
}

// stopRetryLocked cancels a pending retry. Callers hold the manager mutex.
func (e *entry) stopRetryLocked() {
	if e.cancelRetry != nil {
		e.cancelRetry()
		e.cancelRetry = nil
	}
}

// contextOf returns the loaded context for id, for tests.
func (m *Manager) contextOf(id string) Context {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.entries[id]; e != nil {
		return e.ctx
	}
	return Context{}
}

// retryDelays returns the retry delays scheduled for id since the last
// successful connect.
func (m *Manager) retryDelays(id string) []time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.entries[id]; e != nil {
		return append([]time.Duration(nil), e.delays...)
	}
	return nil
}

// Reload re-reads the sources. Unchanged contexts keep their connections and
// every context keeps its ID. Changed and removed ones are dropped, and the
// OnDisconnect hooks run for those that had a live connection. A context
// whose source file turned invalid keeps its last-known entry flagged Invalid
// with the parse error as Message.
func (m *Manager) Reload() { m.reload(true) }

// keepIDsLocked gives every already known context the ID it had, so that an
// ID never silently starts naming another cluster while Spar runs. Callers
// hold m.mu.
func (m *Manager) keepIDsLocked(ctxs []Context, bad map[string]string) {
	prev := make(map[contextRef]string, len(m.entries))
	used := map[string]bool{}
	for id, e := range m.entries {
		prev[refOf(e.ctx)] = id
		if _, isBad := bad[e.ctx.File]; isBad {
			used[id] = true // the entry stays listed
		}
	}
	for i := range ctxs {
		ctxs[i].ID = prev[refOf(ctxs[i])]
		if ctxs[i].ID != "" {
			used[ctxs[i].ID] = true
		}
	}
	for i := range ctxs {
		if ctxs[i].ID == "" {
			ctxs[i].ID = uniqueID(used, ctxs[i].Name, filepath.Base(ctxs[i].File))
		}
	}
}

func (m *Manager) reload(notify bool) {
	ctxs, errs := LoadContexts(m.Sources())
	bad := map[string]string{}
	for _, se := range errs {
		if se.Err != nil && se.Err.Code != apierr.NotFound {
			bad[se.Path] = se.Err.Message
		}
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.keepIDsLocked(ctxs, bad)
	for _, c := range ctxs {
		m.known[absPath(c.File)] = true
	}
	type dropped struct {
		id   string
		conn *Conn
	}
	var drops []dropped
	drop := func(e *entry) {
		if e.conn != nil {
			drops = append(drops, dropped{e.ctx.ID, e.conn})
		}
		m.dropLocked(e)
	}
	var changed, removed []*entry
	next := map[string]*entry{}
	var order []string
	for _, c := range ctxs {
		old := m.entries[c.ID]
		if old != nil && old.ctx == c {
			if old.invalid {
				old.invalid, old.message = false, ""
				changed = append(changed, old)
			}
			next[c.ID] = old
		} else {
			if old != nil {
				drop(old)
			}
			e := &entry{ctx: c, state: Disconnected}
			next[c.ID] = e
			changed = append(changed, e)
		}
		order = append(order, c.ID)
	}
	for _, id := range m.order {
		old := m.entries[id]
		if _, ok := next[id]; ok {
			continue
		}
		if msg, isBad := bad[old.ctx.File]; isBad {
			if !old.invalid || old.message != msg {
				old.invalid, old.message = true, msg
				changed = append(changed, old)
			}
			next[id] = old
			order = append(order, id)
			continue
		}
		drop(old)
		removed = append(removed, old)
	}
	m.entries, m.order = next, order
	m.bindTagsLocked()
	// Snapshot only now: tags resolve against the re-bound config.
	infos := make([]Info, 0, len(changed)+len(removed))
	for _, e := range changed {
		infos = append(infos, m.infoLocked(e))
	}
	for _, e := range removed {
		gone := m.infoLocked(e)
		gone.State = Disconnected
		infos = append(infos, gone)
	}
	hooks := append([]func(string, *Conn){}, m.onDisconnect...)
	m.mu.Unlock()
	if notify {
		m.send(infos...)
	}
	for _, d := range drops {
		for _, h := range hooks {
			h(d.id, d.conn)
		}
	}
}

// dropLocked releases e's timer and connection. Callers hold m.mu.
func (m *Manager) dropLocked(e *entry) {
	e.stopRetryLocked()
	e.abortFlightLocked(nil)
	e.setConnLocked(nil)
}

// Close stops all retries and drops every connection.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	for _, e := range m.entries {
		m.dropLocked(e)
		if e.state != Disconnected {
			e.state = Disconnected
		}
	}
	m.mu.Unlock()
	m.cancel()
}
