// Package subscription - hybrid_buffer.go - Per-UID buffer with backpressure signaling for bulk sync phase
//
// HybridBuffer combines two strategies:
// 1. Per-UID storage: keeps only latest event per UID (compression)
// 2. Backpressure signal: notifies when buffer is getting full (early warning)
//
// This ensures:
// - Latest version of each resource is NEVER lost (guaranteed)
// - Memory is bounded (hard limit)
// - Caller can react before drops occur (soft limit backpressure)
//
// Used during bulk sync to collect events that arrive while sending initial state.
// Zero-goroutine implementation with bounded memory.
package subscription

import (
	"sync"
	"sync/atomic"
)

// HybridBuffer stores latest event per UID with backpressure signaling.
// Thread-safe for concurrent TryPush() calls (the event handler's; Push is the
// same without the closed check).
type HybridBuffer struct {
	mu     sync.Mutex
	events map[string]ResourceEvent // UID → latest event
	order  []string                 // insertion order for FIFO drain

	softLimit int // Signal backpressure at this UID count (default: 80% of hard)
	hardLimit int // Never exceed this UID count (drop oldest, should be rare)

	// closed is set by Drain and cleared by Clear: an event offered (TryPush)
	// after the drain took the buffer goes live instead of waiting, unseen,
	// for the next cycle's Clear.
	closed bool

	// Backpressure signal (atomic for lock-free reads from IsBackpressured())
	backpressure atomic.Bool

	// Metrics counters (protected by mu, read via Stats())
	updatesCompressed int64 // Events that updated existing UID (compression count)
	backpressureHits  int64 // Times backpressure was signaled
	droppedUIDs       int64 // UIDs dropped at hard limit (should be 0 normally)
	drainCount        int64
}

// NewHybridBuffer creates buffer with soft/hard limits.
// hardLimit should come from config.Subscription.EventBufferSize (default: 10000)
// softLimit is automatically set to 80% of hardLimit.
func NewHybridBuffer(hardLimit int) *HybridBuffer {
	if hardLimit <= 0 {
		hardLimit = 10000 // default from config.EventBufferSize
	}
	softLimit := hardLimit * 80 / 100 // 80% threshold for backpressure
	if softLimit < 1 {
		softLimit = 1
	}

	return &HybridBuffer{
		events:    make(map[string]ResourceEvent),
		order:     make([]string, 0, 64), // Pre-allocate for typical case
		softLimit: softLimit,
		hardLimit: hardLimit,
	}
}

// Push adds or updates event for UID. Thread-safe.
// uid is extracted by caller via extractUIDAndRV() (avoids duplicating type assertion logic).
// - If UID exists: updates to latest version (compression, O(1))
// - If new UID at soft limit: signals backpressure
// - If new UID at hard limit: drops oldest UID (safety net)
// Returns the evicted UID ("" when none — the caller marks it for repair)
// and ok=false when uid is empty or hard limit forces a drop.
func (b *HybridBuffer) Push(uid string, event ResourceEvent) (evicted string, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pushLocked(uid, event)
}

// TryPush is Push unless Drain has closed the buffer: then taken is false and
// the caller sends the event live. The check and the push are one step under
// mu, so an event is either drained or refused, never left behind.
func (b *HybridBuffer) TryPush(uid string, event ResourceEvent) (evicted string, taken bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return "", false
	}
	evicted, _ = b.pushLocked(uid, event)
	return evicted, true
}

func (b *HybridBuffer) pushLocked(uid string, event ResourceEvent) (evicted string, ok bool) {
	if uid == "" {
		return "", false // Invalid event, no UID
	}

	// Case 1: UID already tracked → just update (compression!)
	if _, exists := b.events[uid]; exists {
		b.events[uid] = event
		b.updatesCompressed++
		return "", true
	}

	// Case 2: New UID at hard limit → drop oldest UID (safety net)
	if len(b.order) >= b.hardLimit {
		// Remove oldest UID to make room.
		// NOTE: b.order[1:] leaves a dead string reference in the underlying array prefix.
		// This is acceptable: drops are rare (safety net only), and the dead prefix is
		// bounded by hardLimit. When cap is exhausted, append() allocates a fresh array.
		evicted = b.order[0]
		b.order = b.order[1:]
		delete(b.events, evicted)
		b.droppedUIDs++
	}

	// Case 3: New UID at soft limit → signal backpressure
	if len(b.order) >= b.softLimit && !b.backpressure.Load() {
		b.backpressure.Store(true)
		b.backpressureHits++
	}

	// Add new UID
	b.order = append(b.order, uid)
	b.events[uid] = event

	return evicted, evicted == "" // ok=false if we had to drop to make room
}

// Drain returns all events in FIFO order, clears the buffer and closes it
// for TryPush until the next Clear. Returns nil if buffer is empty.
func (b *HybridBuffer) Drain() []ResourceEvent {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.closed = true
	if len(b.order) == 0 {
		return nil
	}

	b.drainCount++
	result := make([]ResourceEvent, 0, len(b.order))
	for _, uid := range b.order {
		if event, ok := b.events[uid]; ok {
			result = append(result, event)
		}
	}

	// Clear buffer (reassign both map AND slice to release old references)
	b.events = make(map[string]ResourceEvent)
	b.order = make([]string, 0, 64)
	b.backpressure.Store(false)

	return result
}

// IsBackpressured returns true when buffer is above soft limit.
// Caller (informer/manager) can use this to slow down event processing.
// Lock-free read via atomic.Bool.
func (b *HybridBuffer) IsBackpressured() bool {
	return b.backpressure.Load()
}

// Len returns current unique UID count. Thread-safe.
func (b *HybridBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.events)
}

// Clear discards all buffered events and opens the buffer. Thread-safe.
func (b *HybridBuffer) Clear() {
	b.mu.Lock()
	b.closed = false
	b.events = make(map[string]ResourceEvent)
	b.order = make([]string, 0, 64)
	b.backpressure.Store(false)
	b.mu.Unlock()
}

// ResetStats zeroes all cumulative counters. Thread-safe.
// Called at the start of each bulk sync cycle to prevent cumulative metrics across cycles.
func (b *HybridBuffer) ResetStats() {
	b.mu.Lock()
	b.updatesCompressed = 0
	b.backpressureHits = 0
	b.droppedUIDs = 0
	b.drainCount = 0
	b.mu.Unlock()
}

// Stats returns buffer metrics. Thread-safe.
// Returns: bufferedUIDs, updatesCompressed, backpressureHits, droppedUIDs, drainCount
func (b *HybridBuffer) Stats() (bufferedUIDs int, compressed, backpressureHits, dropped, drains int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.events), b.updatesCompressed, b.backpressureHits, b.droppedUIDs, b.drainCount
}

// NOTE: No extractUID() method — caller passes uid from extractUIDAndRV()
// to avoid duplicating type assertion logic (SubscriptionManager.extractUIDAndRV
// in manager_bulk.go).
//
// NOTE: Drain() returns []ResourceEvent without UIDs. The drain loop must re-extract
// UIDs via extractUIDAndRV(). This is a conscious trade-off: simpler API (Drain returns
// events only) at the cost of O(n) redundant type assertions. Acceptable because drain
// happens once per bulk sync, and extractUIDAndRV is lightweight (two type assertions).
// Future optimization: Drain() could return []struct{UID string; Event ResourceEvent}.
