// subscription_registry.go — subId-scoped watcher registry with four-layer defense.
// Extracted from scout.go to keep that file bounded and to unit-test the registry
// in isolation.
//
// Layer 1: explicit Stop (CancelBySubID), invoked by per-call unsubscribe closures.
// Layer 2: clientSessionId supersession on new-session heartbeat (5s grace window).
// Layer 3: heartbeat-driven TTL reaper (12min TTL, 2min tick).
// Layer 4: handled JS-side (App Nap / clock-skew watcher) — see useSubscriptionLifecycle.
//
// Why a dedicated file: scout.go is the central Wails-binding file.
// Subscription bookkeeping is independent state with its own concurrency invariants
// (mu protects map + pendingSupersession + currentClientSessID together); isolating
// it in its own file enables targeted unit testing without an embedded.App instance.
package backend

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// Reaper / supersession timing constants. Exported (capitalized) so tests can
// pass shorter values via StartReaper without changing production defaults.
const (
	DefaultReaperTick        = 2 * time.Minute
	DefaultReaperTTL         = 12 * time.Minute
	DefaultSupersessionGrace = 5 * time.Second
)

// subscriptionInfo holds the per-subscription state owned by subscriptionRegistry.
// Lock discipline: every field is protected by subscriptionRegistry.mu — never
// mutate from outside the registry.
//
// Note on `done`: currently NOT consumed by the registry, callers, or tests.
// Every Watch* callsite does `defer close(done)` in its streaming goroutine, so
// the channel becomes signalled on natural exit — but nothing waits on it
// today. Kept as a forward-looking instrumentation hook for a future
// synchronous drain barrier (`Shutdown(timeout)` could `<-info.done` for every
// active sub before letting Scout tear down). Removing it would simplify the
// type but lose that affordance; rather than churn the Register signature
// across 8 callsites + tests, the field stays as documented design space.
type subscriptionInfo struct {
	cancel          context.CancelFunc
	done            chan struct{}
	clientSessionID string
	family          string // "podlogs" | "controllerlogs" | "namespace-events" | ...
	registeredAt    time.Time
	lastSeen        time.Time
}

// subscriptionRegistry tracks all active per-call subscriptions keyed by their
// frontend-generated UUID. Replaces the previous watcherInfo + watchers map +
// replaceWatcher/closeWatcher trio with subId-scoped semantics.
type subscriptionRegistry struct {
	mu                  sync.Mutex
	subs                map[string]*subscriptionInfo
	currentClientSessID string
	pendingSupersession map[string]*time.Timer

	// Counters exported via Stats() for observability (atomic, lock-free reads).
	cReap      atomic.Uint64
	cSupersede atomic.Uint64
	cHeartbeat atomic.Uint64
	cRegister  atomic.Uint64
	cCancel    atomic.Uint64
}

// newSubscriptionRegistry constructs an empty registry. Reaper is NOT auto-started;
// caller invokes StartReaper(ctx, tick, ttl) at backend initialization.
func newSubscriptionRegistry() *subscriptionRegistry {
	return &subscriptionRegistry{
		subs:                make(map[string]*subscriptionInfo),
		pendingSupersession: make(map[string]*time.Timer),
	}
}

// Register adds a new subscription. Returns error if subID/clientSessID is empty
// or if subID is already registered (defensive: callers must generate unique UUIDs).
//
// Note: subID is the authoritative key; we never coalesce by family/params. A
// duplicate-subID call is always a programmer error (UUID collision is statistically
// impossible) — surfacing it as an error rather than silent overwrite catches the
// bug at the callsite.
func (r *subscriptionRegistry) Register(subID, clientSessID, family string, cancel context.CancelFunc, done chan struct{}) error {
	if subID == "" {
		return fmt.Errorf("subscriptionId is required")
	}
	if clientSessID == "" {
		return fmt.Errorf("clientSessionId is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.subs[subID]; exists {
		return fmt.Errorf("subscriptionId %s already registered", subID)
	}
	now := time.Now()
	r.subs[subID] = &subscriptionInfo{
		cancel:          cancel,
		done:            done,
		clientSessionID: clientSessID,
		family:          family,
		registeredAt:    now,
		lastSeen:        now,
	}
	r.cRegister.Add(1)
	return nil
}

// CancelBySubID cancels the subscription identified by subID (Layer 1 explicit stop).
// No-op if subID is unknown (already exited, never registered, or already cancelled
// by another path). Idempotent — safe to call from racing unsubscribe + supersession
// + reaper without coordination.
//
// Cancel is invoked OUTSIDE the registry lock to avoid deadlock with the goroutine's
// deferred RemoveOnExit (which also takes the lock).
func (r *subscriptionRegistry) CancelBySubID(subID string) {
	r.mu.Lock()
	info, ok := r.subs[subID]
	r.mu.Unlock()
	if !ok {
		return
	}
	info.cancel()
	r.cCancel.Add(1)
}

// RemoveOnExit deletes the map entry. Called from the watcher goroutine's defer
// chain after natural exit (stream.Recv() returned error OR context cancelled).
// Idempotent — safe to call twice (e.g., racing reaper + natural exit).
func (r *subscriptionRegistry) RemoveOnExit(subID string) {
	r.mu.Lock()
	delete(r.subs, subID)
	// Cancel any pending supersession timer — the sub is gone anyway.
	if t, pending := r.pendingSupersession[subID]; pending {
		t.Stop()
		delete(r.pendingSupersession, subID)
	}
	r.mu.Unlock()
}

// StartReaper launches the TTL-based cancellation goroutine bound to ctx.
// The goroutine exits cleanly on ctx.Done() (typically b.serverCtx at app shutdown).
// Caller stores the context's cancel function for explicit reaper shutdown via
// Shutdown(); ctx.Done() is the canonical termination path.
//
// Single instance per registry — R6 risk (reaper itself leaks) is structurally
// impossible because the goroutine has only one termination edge (ctx.Done).
func (r *subscriptionRegistry) StartReaper(ctx context.Context, tick, ttl time.Duration) {
	go func() {
		ticker := time.NewTicker(tick)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				r.reapExpired(now, ttl)
			}
		}
	}()
}

// OnHeartbeat refreshes lastSeen for the listed subIDs (Layer 3) AND triggers
// Layer-2 supersession if clientSessID differs from the most recent one observed.
//
// Layer 2 rationale: when a new app instance (after force-reload or crash recover)
// starts heartbeating with a fresh clientSessionId, any subs still registered
// under the OLD clientSessionId must be cancelled — they belong to a process
// that's no longer alive (or has lost ownership). A 5s grace window absorbs
// reorder windows where the old session sends a final heartbeat after the new
// one starts; if the old session is genuinely alive, it will heartbeat within
// the grace and its pending-cancel timer will be cleared.
//
// Empty clientSessID is silently ignored (defensive: malformed IPC).
func (r *subscriptionRegistry) OnHeartbeat(clientSessID string, subIDs []string) {
	if clientSessID == "" {
		return
	}
	r.cHeartbeat.Add(1)
	now := time.Now()

	r.mu.Lock()
	// Layer 3: refresh lastSeen for every reported subID. Unknown subIDs are
	// silently skipped (JS may report a sub the backend has already reaped /
	// cancelled — this is benign and self-healing).
	for _, subID := range subIDs {
		if info, ok := r.subs[subID]; ok {
			info.lastSeen = now
			// Sub is alive again — cancel any pending supersession timer.
			if t, pending := r.pendingSupersession[subID]; pending {
				t.Stop()
				delete(r.pendingSupersession, subID)
			}
		}
	}

	// Layer 2: detect new clientSessionID and schedule cancellation for the
	// OLD session's subs after the grace window. If currentClientSessID is
	// empty (first-ever heartbeat) we simply adopt it — no supersession.
	if r.currentClientSessID != "" && clientSessID != r.currentClientSessID {
		oldID := r.currentClientSessID
		for subID, info := range r.subs {
			if info.clientSessionID != oldID {
				continue
			}
			if _, already := r.pendingSupersession[subID]; already {
				continue
			}
			victim := subID
			r.pendingSupersession[victim] = time.AfterFunc(DefaultSupersessionGrace, func() {
				// Timer callback runs without the registry lock. Acquire it
				// here only to remove the pending entry; CancelBySubID does
				// its own locking.
				r.mu.Lock()
				delete(r.pendingSupersession, victim)
				r.mu.Unlock()
				r.CancelBySubID(victim)
				r.cSupersede.Add(1)
				fmt.Printf("[Registry] supersession: cancelled stale sub %s (old clientSessID %s)\n", victim, oldID)
			})
		}
	}
	r.currentClientSessID = clientSessID
	r.mu.Unlock()
}

// SubscriptionStats — observability snapshot exposed to
// the frontend via ScoutBackend.GetSubscriptionStats. Field shape stays JSON-
// stable so the Settings → Memory panel can bind to it directly.
type SubscriptionStats struct {
	Total               int            `json:"total"`
	ByFamily            map[string]int `json:"byFamily"`
	ReaperCancels       uint64         `json:"reaperCancels"`
	SupersessionCancels uint64         `json:"supersessionCancels"`
	HeartbeatsReceived  uint64         `json:"heartbeatsReceived"`
	RegisterCount       uint64         `json:"registerCount"`
	ExplicitCancels     uint64         `json:"explicitCancels"`
}

// Stats returns a current snapshot of registry counters + per-family
// aggregation. Lock-acquired for the family map walk; counters use atomic
// reads so the snapshot is consistent but not transactionally so (the
// counters and the map walk happen at slightly different points in time —
// fine for diagnostics, not load-bearing).
func (r *subscriptionRegistry) Stats() SubscriptionStats {
	r.mu.Lock()
	byFam := make(map[string]int)
	for _, info := range r.subs {
		byFam[info.family]++
	}
	total := len(r.subs)
	r.mu.Unlock()
	return SubscriptionStats{
		Total:               total,
		ByFamily:            byFam,
		ReaperCancels:       r.cReap.Load(),
		SupersessionCancels: r.cSupersede.Load(),
		HeartbeatsReceived:  r.cHeartbeat.Load(),
		RegisterCount:       r.cRegister.Load(),
		ExplicitCancels:     r.cCancel.Load(),
	}
}

// reapExpired collects subIDs whose lastSeen exceeds ttl and cancels them.
// Two-phase implementation: (1) collect victims under lock, (2) cancel outside lock.
// This avoids deadlock with the goroutine's deferred RemoveOnExit (which also
// takes the lock when the context cancellation propagates through stream.Recv).
func (r *subscriptionRegistry) reapExpired(now time.Time, ttl time.Duration) {
	r.mu.Lock()
	victims := make([]string, 0)
	for subID, info := range r.subs {
		if now.Sub(info.lastSeen) > ttl {
			victims = append(victims, subID)
		}
	}
	r.mu.Unlock()
	for _, subID := range victims {
		r.CancelBySubID(subID)
		r.cReap.Add(1)
		fmt.Printf("[Registry] reaper: cancelled stale subscription %s\n", subID)
	}
}
