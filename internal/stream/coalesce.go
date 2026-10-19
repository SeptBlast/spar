package stream

import "sort"

type pendingKind int

const (
	kindAdd pendingKind = iota
	kindUpdate
	kindRemove
)

type pending struct {
	kind pendingKind
	row  Row
}

// Coalescer merges bursts of per-key changes into one batch per Flush.
//
// It is NOT internally synchronised: the owner (the hub) must hold a mutex
// around every call.
//
// Merge rules: Add+Update = Add (latest state); Add+Remove = nothing;
// Update+Remove = Remove; Remove+Add = Update. When the number of distinct
// pending keys exceeds the limit, the pending set is cleared and the next
// Flush reports overflow=true (the caller should resync); changes arriving
// after the overflow and before that Flush are dropped.
type Coalescer struct {
	limit    int
	pending  map[string]pending
	overflow bool
}

// NewCoalescer returns a Coalescer that overflows beyond limit distinct keys.
func NewCoalescer(limit int) *Coalescer {
	return &Coalescer{limit: limit, pending: map[string]pending{}}
}

// Add records a newly seen row.
func (c *Coalescer) Add(r Row) {
	if c.overflow {
		return
	}
	kind := kindAdd
	if p, ok := c.pending[r.Key]; ok && p.kind == kindRemove {
		kind = kindUpdate
	}
	c.set(r.Key, pending{kind: kind, row: r})
}

// Update records a changed row.
func (c *Coalescer) Update(r Row) {
	if c.overflow {
		return
	}
	kind := kindUpdate
	if p, ok := c.pending[r.Key]; ok && p.kind == kindAdd {
		kind = kindAdd
	}
	c.set(r.Key, pending{kind: kind, row: r})
}

// Remove records a deleted key.
func (c *Coalescer) Remove(key string) {
	if c.overflow {
		return
	}
	if p, ok := c.pending[key]; ok && p.kind == kindAdd {
		delete(c.pending, key)
		return
	}
	c.set(key, pending{kind: kindRemove})
}

func (c *Coalescer) set(key string, p pending) {
	c.pending[key] = p
	if len(c.pending) > c.limit {
		c.overflow = true
		c.pending = map[string]pending{}
	}
}

// Flush returns the coalesced batch, sorted by key, and resets the Coalescer.
// The slices are never nil. On overflow all three are empty and overflow is true.
func (c *Coalescer) Flush() (added, updated []Row, removed []string, overflow bool) {
	added, updated, removed = []Row{}, []Row{}, []string{}
	overflow = c.overflow
	keys := make([]string, 0, len(c.pending))
	for k := range c.pending {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		p := c.pending[k]
		switch p.kind {
		case kindAdd:
			added = append(added, p.row)
		case kindUpdate:
			updated = append(updated, p.row)
		case kindRemove:
			removed = append(removed, k)
		}
	}
	c.pending = map[string]pending{}
	c.overflow = false
	return
}
