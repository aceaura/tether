package wire

import (
	"sync"
	"time"
)

// Dedupe is a MsgID dedup table. The at-most-once landing point: the agent's
// handleCommand calls Seen(msgID) first, registering before execution — the
// same semantics as qcs-bridge's delete-before-execute (design.md §3.5).
type Dedupe struct {
	mu     sync.Mutex
	window time.Duration
	now    func() time.Time
	seen   map[string]time.Time
}

// NewDedupe builds a dedup table with an injectable clock.
func NewDedupe(window time.Duration, now func() time.Time) *Dedupe {
	if now == nil {
		now = time.Now
	}
	return &Dedupe{window: window, now: now, seen: make(map[string]time.Time)}
}

// Seen checks and registers: true means the message was already seen and the
// caller must drop it.
func (d *Dedupe) Seen(msgID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.seen[msgID]; ok {
		return true
	}
	d.seen[msgID] = d.now()
	return false
}

// Sweep drops records older than the window to avoid unbounded growth.
func (d *Dedupe) Sweep() {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	for id, t := range d.seen {
		if now.Sub(t) > d.window {
			delete(d.seen, id)
		}
	}
}
