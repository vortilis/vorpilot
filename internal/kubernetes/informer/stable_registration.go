// stable_registration.go — the handle AddEventHandlerWithRegistration returns.
// The holder keeps it for the informer's whole life as the key for RemoveEventHandler;
// a revive swaps only the inner registration it carries. client-go's own registration
// must not be that key: its processorListener points at its sharedIndexInformer (the
// sync checker), so a kept registration kept the first inner informer and its whole
// store reachable after every revive. ReplayDelivered hands out the inner
// registration's own sync channel for a bounded wait.
package informer

import (
	"sync"
	"sync/atomic"

	"k8s.io/client-go/tools/cache"
)

// stableRegistration answers for the current inner registration. Safe for concurrent
// use: a revive swaps the inner registration under handlersMutex, HasSynced reads it
// without that lock. The inner registration is nil while a revive could not attach the
// handler; HasSynced is then false.
type stableRegistration struct {
	inner atomic.Pointer[cache.ResourceEventHandlerRegistration]

	// checker polls HasSynced, so it never holds an inner registration — a checker
	// handed out before a revive would otherwise pin the dead informer. removed stops
	// its poll once the handler is removed.
	checker    *pollingChecker
	removed    chan struct{}
	removeOnce sync.Once
}

func newStableRegistration(inner cache.ResourceEventHandlerRegistration) *stableRegistration {
	r := &stableRegistration{removed: make(chan struct{})}
	r.checker = newPollingChecker("informer handler registration", r.HasSynced, r.removed)
	r.set(inner)
	return r
}

func (r *stableRegistration) set(inner cache.ResourceEventHandlerRegistration) {
	r.inner.Store(&inner)
}

// current returns the inner registration, nil if the last revive could not attach.
func (r *stableRegistration) current() cache.ResourceEventHandlerRegistration {
	return *r.inner.Load()
}

// markRemoved ends the checker's poll; idempotent.
func (r *stableRegistration) markRemoved() {
	r.removeOnce.Do(func() { close(r.removed) })
}

// HasSynced reports the current inner registration's sync.
func (r *stableRegistration) HasSynced() bool {
	inner := r.current()
	return inner != nil && inner.HasSynced()
}

// HasSyncedChecker is done once HasSynced first reports true; it never closes for a
// handler removed before that. Waiting on Done starts a poll that ends at sync or at
// RemoveEventHandler: a holder that waits must remove its handler when it lets go,
// or the poll — and through it this holder and its informer's store — stays.
func (r *stableRegistration) HasSyncedChecker() cache.DoneChecker { return r.checker }

// ReplayDelivered returns a channel closed once a handler registered through
// AddEventHandlerWithRegistration has received the source's replay of its cache:
// client-go's own channel, not the 100 ms poll of HasSyncedChecker.
// It is the channel of the inner registration current at the call — a waiter
// bounds its wait, a revive meanwhile replaces that registration. A namespace
// set replays before registration returns, and a registration without an inner
// one has nothing to deliver: closed.
func ReplayDelivered(registration cache.ResourceEventHandlerRegistration) <-chan struct{} {
	switch r := registration.(type) {
	case nil:
		return closedChannel
	case *stableRegistration:
		if inner := r.current(); inner != nil {
			return inner.HasSyncedChecker().Done()
		}
		return closedChannel
	case *setRegistration:
		return closedChannel
	}
	return registration.HasSyncedChecker().Done()
}
