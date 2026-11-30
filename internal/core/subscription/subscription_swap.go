// subscription_swap.go — moving an open subscription to another informer:
// the bindings changed so that the caller now reads with more
// groups (or with their own name), and the informer of the new identity must
// replace the one the subscription reads. The stream stays open; the client
// gets what it gets after an informer recovery today — a recovery bulk sync,
// rows kept in the shadow buffer and pruned at its end.
//
// The new informer is acquired and synced outside the event loop (rekey.go)
// and handed over in a one-slot mailbox; the loop alone retires the old
// handler, binds the new one, swaps its own source and runs the bulk sync,
// so nothing else ever sees two sources at once.
package subscription

import (
	"time"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// sourceSwap is a new source waiting for the event loop: the informer and the
// identity and bindings generation it was acquired for.
type sourceSwap struct {
	manager    *SubscriptionManager
	source     *informer.ManagedInformer
	identity   informer.Identity
	generation access.SubjectsGeneration
}

// release gives back an informer the subscription never started reading:
// stopped at once when nobody else holds it.
func (s *sourceSwap) release() {
	if s.manager.informerPool != nil {
		_ = s.manager.informerPool.ReleaseInformerNow(s.source)
	}
}

// retire stops the handler for good: its error episode is reset (the timeout
// monitor exits), and every later callback is dropped. Returns whether an
// episode was open, since when and its last code — RECONNECTED tells the
// client the subscription is healthy again.
func (h *subscriptionEventHandler) retire() (wasInError bool, downtime time.Duration, lastCode scoutv1.ErrorInfo_ErrorCode) {
	h.actMu.Lock()
	defer h.actMu.Unlock()
	h.errorMutex.Lock()
	defer h.errorMutex.Unlock()
	wasInError = !h.errorStartTime.IsZero()
	if wasInError {
		downtime = time.Since(h.errorStartTime)
	}
	lastCode = h.lastErrorCode
	h.errorStartTime = time.Time{}
	h.lastRetryTime = time.Time{}
	h.lastErrorCause = nil
	h.retired.Store(true)
	return wasInError, downtime, lastCode
}

// offerSwap hands swap to the event loop. A swap still waiting is
// superseded — its informer is released. If the subscription has ended, the
// offered swap is taken back and released here: the loop may already be gone.
// Exactly one of the loop, a later offer or this check takes each swap
// (one atomic Swap each), so no informer is released twice or never.
func (s *Subscription) offerSwap(swap *sourceSwap) (superseded bool) {
	if previous := s.pendingSwap.Swap(swap); previous != nil {
		previous.release()
		superseded = true
	}
	select {
	case s.swapSignal <- struct{}{}:
	default: // the loop has a signal pending already
	}
	if s.ctx.Err() != nil {
		if taken := s.pendingSwap.Swap(nil); taken != nil {
			taken.release()
		}
	}
	return superseded
}

// staleSourceEvent: an informer event of a source the subscription has left
// (queued or buffered before the swap).
func staleSourceEvent(subscription *Subscription, event ResourceEvent) bool {
	return event.SourceGeneration != 0 && event.SourceGeneration != subscription.sourceGeneration.Load()
}

// dropPendingSwap releases a swap the loop will never take (it is exiting).
func (s *Subscription) dropPendingSwap() {
	if taken := s.pendingSwap.Swap(nil); taken != nil {
		taken.release()
	}
}

// applySwap moves the subscription to the pending swap's source; the event
// loop's own source variable is updated through current. Runs on the event
// loop only. A subscription already ending takes no swap: the loop's select
// may pick the swap signal over a done context, and the handler's exit
// releases the pending one (dropPendingSwap).
func (sm *SubscriptionManager) applySwap(subscription *Subscription, current *informer.Source) {
	if subscription.ctx.Err() != nil {
		return
	}
	swap := subscription.pendingSwap.Swap(nil)
	if swap == nil {
		return
	}
	old := subscription.boundSource()
	previousGeneration := subscription.sourceGeneration.Load()

	// The new source replays its cache on registration: into the bulk buffer
	// (cleared by the bulk sync below), never as live events. The buffer is
	// reopened: the previous cycle's drain closed it.
	phaseBefore := sm.openReplayBuffer(subscription)
	generation := subscription.sourceGeneration.Add(1)
	handler := &subscriptionEventHandler{subscription: subscription, manager: sm, generation: generation}
	registration, err := swap.source.AddEventHandlerWithRegistration(handler)
	if err != nil {
		subscription.sourceGeneration.Store(previousGeneration)
		sm.closeReplayBuffer(subscription, phaseBefore)
		swap.release()
		// Events the old source buffered meanwhile are not drained: a recovery
		// bulk sync (through the repair's overflow) catches the client up.
		subscription.markDirty("")
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.subscriptionID, "error": err.Error(),
		}).Warn("Informer identity change: registering on the new source failed; staying on the old one")
		countRekey(rekeyKept)
		return
	}

	var wasInError bool
	var downtime time.Duration
	var lastCode scoutv1.ErrorInfo_ErrorCode
	if old != nil {
		if old.handler != nil {
			wasInError, downtime, lastCode = old.handler.retire()
		}
		_ = old.remove()
	}
	// The old reference is this loop's to drop now — stopped at once when it
	// was the last (ReleaseInformerNow); Unsubscribe will release the new one.
	previousRelease, ownsPrevious := subscription.release.Load().take()
	newSource := swap.source
	subscription.bindSource(newSource, registration, handler)
	subscription.ownCache.Store(cacheViewOf(newSource))
	subscription.setRelease(func() { sm.releaseAcquiredInformer(subscription, newSource) })
	subscription.identity.setCurrent(swap.identity, swap.generation)
	*current = newSource

	if wasInError {
		if err := sm.sendReconnectedEvent(subscription, downtime, lastCode); err != nil {
			sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"subscription_id": subscription.subscriptionID, "error": err.Error(),
			}).Warn("Informer identity change: RECONNECTED not sent")
		}
	}
	sm.awaitReplay(subscription, newSource, registration)
	sm.performBulkSyncCycle(subscription, swap.source, "recovery")
	if subscription.ctx.Err() == nil {
		sm.transitionSubscription(subscription, STATE_LIVE, "Informer identity changed", LIVE)
	}
	if ownsPrevious {
		if previous, ok := old.sourceInformer(); ok && sm.informerPool != nil {
			_ = sm.informerPool.ReleaseInformerNow(previous)
		} else {
			previousRelease()
		}
	}
	countRekey(rekeySwapped)
	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": subscription.subscriptionID, "kind": string(swap.identity.Kind),
		"was_in_error": wasInError,
	}).Info("Informer identity changed: the subscription reads a new informer")
}
