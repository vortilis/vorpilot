// aggregator_source.go — what an aggregator holds of the informer pool, and the
// lifecycle lock that guards taking and giving it back.
//
// A source is published as one immutable record — the informer (or namespace
// set), the one-shot release of exactly that instance and the invalidation
// generation it was taken in — behind an atomic pointer: event handlers,
// debounce flushes and poll callbacks read it without a lock, and a replaced
// source is never half-visible. Releasing by key is gone: after
// InformerPool.InvalidateCluster a new informer sits under the same key, and a
// release by key took its reference away.
//
// Lock order: ManagedAggregator.mutex → aggregatorLifecycle.mu → a PollerEntry's
// locks (poller start and cleanup) and the source's own locks (an informer's
// handlersMutex → mutex; a namespace set's fwdMu, under which a registration
// replays synchronously) → the aggregator's debounce, index and spec locks,
// which its handlers take. Event handlers and recalculations never take the
// lifecycle lock: Start, Stop, invalidation, reconcileSource and the poller
// restore own it, and none of them holds it while acquiring a source or
// waiting for its sync.
package metrics

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/client-go/tools/cache"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

// errAggregatorStopping: Stop came while Start or a reconcile was in progress;
// what that call took has been given back.
var errAggregatorStopping = errors.New("aggregator is stopping")

// sourceAcquireTimeout bounds taking a source outside Start (the reconcile): a
// hung API server must not hang the invalidation hook or the health check.
const sourceAcquireTimeout = 30 * time.Second

// sourceSyncTimeout bounds the wait for a reconciled source's first list
// before the spec rebuild; the health check retries after it.
const sourceSyncTimeout = time.Minute

// heldSource is one source an aggregator holds.
type heldSource[S informer.Source] struct {
	source  S
	release func() // sync.OnceFunc: releases exactly source, once
	// generation is the aggregator's invalidation generation when the source
	// was taken: a namespace set taken before the last invalidation of its
	// cluster serves members the pool has removed.
	generation uint64
}

// sourceSlot publishes the aggregator's current source of one kind.
type sourceSlot[S informer.Source] struct {
	held atomic.Pointer[heldSource[S]]
}

// get returns the published source; false while none is (before Start, during
// an invalidation, after Stop) — callers then read and write nothing.
func (s *sourceSlot[S]) get() (S, bool) {
	if held := s.held.Load(); held != nil {
		return held.source, true
	}
	var none S
	return none, false
}

// publish makes held the current source. Requires the lifecycle lock.
func (s *sourceSlot[S]) publish(held *heldSource[S]) {
	s.held.Store(held)
}

// unpublishAndRelease clears the slot and releases what it held. Requires the
// lifecycle lock.
func (s *sourceSlot[S]) unpublishAndRelease() {
	if held := s.held.Swap(nil); held != nil {
		held.release()
	}
}

// synced reports a published source that finished its initial list.
func (s *sourceSlot[S]) synced() bool {
	source, ok := s.get()
	return ok && source.HasSynced()
}

// current reports a published source the pool still serves (heldCurrent).
func (s *sourceSlot[S]) current(pool *informer.InformerPool, lifecycle *aggregatorLifecycle) bool {
	held := s.held.Load()
	return held != nil && heldCurrent(pool, held, lifecycle)
}

// heldCurrent reports whether held still is what the pool serves. An informer
// the pool no longer holds under its key was invalidated (a credential or
// configuration change). A namespace set is stale once closed, or when taken
// before the last invalidation of its cluster removed its members (during
// Start, or by an older of two parallel reconciles).
func heldCurrent[S informer.Source](pool *informer.InformerPool, held *heldSource[S], lifecycle *aggregatorLifecycle) bool {
	switch source := any(held.source).(type) {
	case *informer.ManagedInformer:
		return informerCurrent(pool, source)
	case *informer.NamespaceSetInformer:
		select {
		case <-source.Done():
			return false
		default:
		}
		return held.generation >= lifecycle.invalidations.Load()
	}
	return true
}

// informerCurrent reports an informer the pool still holds under its key.
func informerCurrent(pool *informer.InformerPool, mi *informer.ManagedInformer) bool {
	current, _ := pool.EntryState(mi)
	return current
}

// acquireInformer takes the cluster-wide informer read with Scout's identity
// and the one-shot release of exactly it.
func acquireInformer(ctx context.Context, pool *informer.InformerPool, clusterName, resourceType string) (*informer.ManagedInformer, func(), error) {
	mi, err := pool.GetOrCreate(ctx, clusterName, resourceType, "")
	if err != nil {
		return nil, nil, err
	}
	return mi, sync.OnceFunc(func() { _ = pool.ReleaseInformer(mi) }), nil
}

// aggregatorLifecycle serializes what changes an aggregator's sources, handler
// registrations and state.
type aggregatorLifecycle struct {
	mu sync.Mutex
	// stopping is set by Stop, under mu, before anything else — and by a
	// CONFIGURATION invalidation the pool stops the aggregator for: a Start or
	// a reconcile that finds it gives back what it took instead of publishing.
	stopping bool
	// stopped is closed with stopping, waking a Start waiting for a sync.
	stopped  chan struct{}
	stopOnce sync.Once

	// invalidations counts the cluster's invalidations the informer pool
	// reported (its OnClusterInvalidated hook), raised before the reconcile.
	invalidations atomic.Uint64
	// rebuildPending: a reconcile published new sources whose caches the spec
	// has not been rebuilt from yet (finishReconcile).
	rebuildPending atomic.Bool
	// recoveryPending: an invalidation told the error callback; the rebuild
	// after the reconcile tells the recovery callback.
	recoveryPending atomic.Bool
	// reconcileFailing: the last acquire failed — later failures log at debug
	// (a removed cluster fails every health check until it is let go).
	reconcileFailing atomic.Bool
}

func newAggregatorLifecycle() *aggregatorLifecycle {
	return &aggregatorLifecycle{stopped: make(chan struct{})}
}

// markStopping sets stopping and wakes waiters. Requires mu.
func (l *aggregatorLifecycle) markStopping() {
	l.stopping = true
	l.stopOnce.Do(func() { close(l.stopped) })
}

// removeRegistration detaches a published handler; nil-safe.
func removeRegistration(source informer.Source, registration cache.ResourceEventHandlerRegistration) error {
	if source == nil || registration == nil {
		return nil
	}
	return source.RemoveEventHandler(registration)
}

// waitSynced waits until every source finished its initial list — polling, as
// a namespace set offers no sync channel — or until ctx ends or Stop comes.
func waitSynced(ctx context.Context, stopped <-chan struct{}, sources ...informer.Source) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		all := true
		for _, source := range sources {
			if !source.HasSynced() {
				all = false
				break
			}
		}
		if all {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-stopped:
			return errAggregatorStopping
		case <-ticker.C:
		}
	}
}

// finishReconcile rebuilds an aggregator's spec from the caches of the sources
// a reconcile published, once they listed, and then tells the recovery
// callback if an invalidation told the error one and the poller is not in
// error itself (pollerInError): a
// pass of its own, so the objects deleted while the aggregator was
// invalidated — or every object of a cluster's former address after a
// CONFIGURATION change — leave the spec with metrics-server or without. synced
// and rebuild read the published sources; the health check calls it again
// when the sync outlasted the wait.
func finishReconcile(lifecycle *aggregatorLifecycle, synced func() bool, rebuild func(), notifyRecovery func()) {
	if !lifecycle.rebuildPending.Load() || !synced() {
		return
	}
	if !lifecycle.rebuildPending.CompareAndSwap(true, false) {
		return
	}
	rebuild()
	if lifecycle.recoveryPending.CompareAndSwap(true, false) {
		notifyRecovery()
	}
}

// pollerInError reports the aggregator's poller in error. Its recovery callback
// then belongs to the poller: a reconcile's recovery signal would announce
// metrics a failing poller does not deliver, and the poller tells no error
// twice (metrics-server scaled to 0). entry is the
// aggregator's pollerEntry field, written under the lifecycle lock.
func pollerInError(lifecycle *aggregatorLifecycle, entry **PollerEntry) bool {
	lifecycle.mu.Lock()
	poller := *entry
	lifecycle.mu.Unlock()
	if poller == nil {
		return false
	}
	inError, _ := poller.IsInError()
	return inError
}

// awaitReconciledSync waits, off the reconcile's goroutine, for the published
// sources to list and runs finishReconcile; a sync slower than
// sourceSyncTimeout is finished by the health check.
func awaitReconciledSync(lifecycle *aggregatorLifecycle, sources func() []informer.Source, synced func() bool, rebuild func(), notifyRecovery func()) {
	ctx, cancel := context.WithTimeout(context.Background(), sourceSyncTimeout)
	defer cancel()
	if err := waitSynced(ctx, lifecycle.stopped, sources()...); err != nil {
		return
	}
	finishReconcile(lifecycle, synced, rebuild, notifyRecovery)
}
