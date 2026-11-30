// Package subscription contains the per-subscription informer event loop.
package subscription

import (
	"context"
	"time"

	toolscache "k8s.io/client-go/tools/cache"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// repairState holds the timers of a subscription's repair: a periodic one (a
// safety net) and one delayed after the first loss, so a batch of losses
// causes a single repair.
type repairState struct {
	ticker  *time.Ticker
	tick    <-chan time.Time // nil — no timer-driven repair
	delay   time.Duration
	timer   *time.Timer
	delayed <-chan time.Time // nil — no repair scheduled after a loss
}

func (sm *SubscriptionManager) subscriptionEventHandler(
	subscription *Subscription,
	source informer.Source,
) {
	defer sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": subscription.subscriptionID,
	}).Debug("Subscription event handler stopped")
	sm.logger.WithField("subscription_id", subscription.subscriptionID).
		Debug("Starting subscription event handler")
	// An informer handed over for a swap and never taken is released however
	// the handler ends — a swap may be offered during the initial sync, which
	// can still fail.
	defer subscription.dropPendingSwap()
	if !sm.prepareSubscriptionEventLoop(subscription, source) {
		return
	}
	repair := sm.newRepairState(subscription)
	defer repair.stop()
	sm.runSubscriptionEventLoop(subscription, source, repair)
}

func (sm *SubscriptionManager) prepareSubscriptionEventLoop(
	subscription *Subscription,
	source informer.Source,
) bool {
	sm.transitionSubscription(
		subscription, STATE_SYNCHRONIZING, "Starting bulk sync", SYNCHRONIZING,
	)
	if !sm.waitForInformerSync(subscription, source) {
		return false
	}
	eventHandler := &subscriptionEventHandler{
		subscription: subscription, manager: sm, generation: subscription.sourceGeneration.Add(1),
	}
	phaseBefore := sm.openReplayBuffer(subscription)
	registration, err := source.AddEventHandlerWithRegistration(eventHandler)
	if err != nil {
		sm.closeReplayBuffer(subscription, phaseBefore)
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.subscriptionID, "error": err.Error(),
		}).Error("Failed to register subscription event handler")
		subscription.cancel()
		return false
	}
	subscription.bindSource(source, registration, eventHandler)
	sm.awaitReplay(subscription, source, registration)
	if source.IsInError() {
		sm.sendReplay(subscription, source, phaseBefore)
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.subscriptionID,
		}).Warn("Informer in error state, skipping initial bulk sync (catch-up ERROR sent)")
		return true
	}
	sm.performBulkSyncCycle(subscription, source, "initial")
	if subscription.ctx.Err() != nil {
		return false
	}
	sm.transitionSubscription(
		subscription, STATE_LIVE, "Bulk sync completed, starting live events", LIVE,
	)
	return true
}

// openReplayBuffer opens the bulk buffer before a handler registers: the source replays its cache on registration — synchronously
// for a namespace set — into the buffer, which the bulk sync that follows
// clears (its snapshot is taken later), never as live events and duplicates
// sent before BULK_SYNC_START. While replayOnly an event whose filter check
// would decode it is buffered unchecked: what is sent of the replay
// is checked where it is sent. The first registration and a source swap
// (applySwap) both open it here; Clear reopens a buffer the previous cycle's
// drain closed. Returns bulkSyncPhase as it was, for the paths without a bulk
// sync to restore.
func (sm *SubscriptionManager) openReplayBuffer(subscription *Subscription) (phaseBefore bool) {
	phaseBefore = subscription.bulkSyncPhase.Load()
	subscription.hybridBuffer.Clear()
	subscription.replayOnly.Store(true)
	subscription.replayEvicted.Store(false)
	subscription.bulkSyncPhase.Store(true)
	subscription.acceptingEvents.Store(true)
	return phaseBefore
}

// closeReplayBuffer ends the replay buffering of a registration that failed:
// the replay is dropped.
func (sm *SubscriptionManager) closeReplayBuffer(subscription *Subscription, phaseBefore bool) {
	subscription.acceptingEvents.Store(false)
	subscription.replayOnly.Store(false)
	subscription.bulkSyncPhase.Store(phaseBefore)
	subscription.hybridBuffer.Clear()
}

// sendReplay ends the replay buffering when no bulk sync follows (the
// informer is in error): what the cache replayed is all the client gets until
// the recovery bulk sync, so it is sent, as it was before the buffer opened at
// registration. Straight to the stream — the event loop has not started — so
// an event that arrives meanwhile (refused by the closed buffer, queued on
// the channel) goes out after it, never before. bulkSyncPhase is
// restored: pod metrics wait for the recovery as before. A replay
// that overflowed the buffer lost objects that may match, which no bulk sync
// would send: the cache itself is sent instead, one object decoded at a time.
func (sm *SubscriptionManager) sendReplay(subscription *Subscription, source informer.Source, phaseBefore bool) {
	subscription.acceptingEvents.Store(false)
	replay := subscription.hybridBuffer.Drain()
	subscription.replayOnly.Store(false)
	subscription.bulkSyncPhase.Store(phaseBefore)
	if subscription.replayEvicted.Swap(false) {
		snapshot := informer.TakeSnapshot(source)
		for i := 0; i < snapshot.Len() && subscription.ctx.Err() == nil; i++ {
			if obj := snapshot.Object(i); obj != nil {
				sm.sendReplayed(subscription, ResourceEvent{Type: "ADDED", Object: obj})
			}
		}
		return
	}
	for _, event := range replay {
		if subscription.ctx.Err() != nil {
			return
		}
		sm.sendReplayed(subscription, event)
	}
}

// sendReplayed sends one event of sendReplay, checking the filters on the
// object decoded to send it when it was buffered unchecked.
func (sm *SubscriptionManager) sendReplayed(subscription *Subscription, event ResourceEvent) {
	uid, resourceVersion := sm.extractUIDAndRV(event.Object)
	event, ok := decodedForSend(event, subscription.resourceType, decodeReplay)
	if !ok {
		recordDrop(subscription, dropPathLive, uid)
		return
	}
	if event, ok = sm.checkedForSend(subscription, uid, event); !ok {
		return
	}
	if err := sm.sendEventToStream(subscription, event); err != nil {
		recordDrop(subscription, dropPathSendError, uid)
		return
	}
	updateBufferedSentRecord(subscription, uid, resourceVersion, event)
}

// awaitReplay lets the source's replay of its cache reach the handler before
// the bulk sync starts. client-go delivers it on its own goroutine:
// without the wait most of it would arrive after the bulk sync's clear, when
// replayOnly is off, and be decoded for the selector. Only for a subscription
// whose selector needs the object (the others check on metadata); not for a
// source in error (its replay is sent as it is); bounded by
// ReplayDeliveryTimeout — past it the bulk sync starts and the rest of the
// replay is checked as it arrives.
func (sm *SubscriptionManager) awaitReplay(
	subscription *Subscription,
	source informer.Source,
	registration toolscache.ResourceEventHandlerRegistration,
) {
	filters := subscription.GetResourceFilters()
	if filters == nil || !filters.NeedsObject() || source.IsInError() {
		return
	}
	timer := time.NewTimer(sm.lifecycleConfig.Subscription.ReplayDeliveryTimeout)
	defer timer.Stop()
	select {
	case <-informer.ReplayDelivered(registration):
	case <-subscription.ctx.Done():
	case <-timer.C:
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.subscriptionID,
		}).Debug("Replay not delivered in time, starting the bulk sync")
	}
}

func (sm *SubscriptionManager) transitionSubscription(
	subscription *Subscription,
	state SubscriptionState,
	reason string,
	fallback SubscriptionStatus,
) {
	stateManager := subscription.GetStateManager()
	if stateManager == nil {
		subscription.SetStatus(fallback)
		return
	}
	if err := stateManager.TransitionTo(state, reason); err != nil {
		message := "Failed to transition subscription state"
		switch state {
		case STATE_SYNCHRONIZING:
			message = "Failed to transition to SYNCHRONIZING state"
		case STATE_LIVE:
			message = "Failed to transition to LIVE state"
		}
		sm.logger.WithFields(map[string]any{
			"subscription_id": subscription.subscriptionID, "error": err.Error(),
		}).Warn(message)
	}
}

func (sm *SubscriptionManager) waitForInformerSync(
	subscription *Subscription,
	source informer.Source,
) bool {
	ctx, cancel := context.WithTimeout(subscription.ctx, 30*time.Second)
	defer cancel()
	for !source.HasSynced() {
		if source.IsInError() {
			sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"subscription_id": subscription.subscriptionID,
			}).Warn("Informer entered error state during cache sync wait, proceeding to catch-up error flow")
			return true
		}
		select {
		case <-ctx.Done():
			sm.abortInformerSync(subscription)
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
	return true
}

func (sm *SubscriptionManager) abortInformerSync(subscription *Subscription) {
	reason := "Informer cache sync timeout"
	if subscription.ctx.Err() != nil {
		reason = "Subscription cancelled during cache sync"
	}
	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": subscription.subscriptionID, "reason": reason,
	}).Error("Cache sync wait aborted, cancelling subscription")
	if stateManager := subscription.GetStateManager(); stateManager != nil {
		_ = stateManager.TransitionTo(STATE_ERROR, reason)
	}
	subscription.cancel()
}

func (sm *SubscriptionManager) newRepairState(subscription *Subscription) *repairState {
	state := &repairState{delay: sm.lifecycleConfig.SubscriptionRepair.Delay}
	if subscription.repairInterval > 0 {
		state.ticker = time.NewTicker(subscription.repairInterval)
		state.tick = state.ticker.C
	}
	return state
}

// schedule delays the repair after a loss by delay; an already scheduled one
// is not moved — continuous losses do not postpone it forever.
func (r *repairState) schedule() { r.scheduleAfter(r.delay) }

// scheduleAfter schedules the repair after d, unless one is already scheduled.
func (r *repairState) scheduleAfter(d time.Duration) {
	if r.delayed != nil {
		return
	}
	r.timer = time.NewTimer(d)
	r.delayed = r.timer.C
}

// fired marks the delayed timer as fired.
func (r *repairState) fired() {
	r.timer, r.delayed = nil, nil
}

func (r *repairState) stop() {
	if r.ticker != nil {
		r.ticker.Stop()
	}
	if r.timer != nil {
		r.timer.Stop()
	}
}

func (sm *SubscriptionManager) runSubscriptionEventLoop(
	subscription *Subscription,
	source informer.Source,
	repair *repairState,
) {
	for {
		select {
		case <-subscription.swapSignal:
			// The source itself changes — the repair and recovery
			// below read the new one from here on.
			sm.applySwap(subscription, &source)
		case event, ok := <-subscription.eventChannel:
			if !ok {
				sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
					"subscription_id": subscription.subscriptionID,
				}).Debug("Event channel closed, exiting event loop")
				return
			}
			sm.processSubscriptionEvent(subscription, event)
		case <-subscription.resyncSignal:
			if !sm.runRecoveryBulkSync(subscription, source) {
				return
			}
		case <-subscription.repairSignal:
			repair.schedule()
		case <-repair.delayed:
			repair.fired()
			if retry := sm.repairSubscription(subscription, source, repairTriggerDropped); retry > 0 {
				repair.scheduleAfter(retry)
			}
		case <-repair.tick:
			if retry := sm.repairSubscription(subscription, source, repairTriggerPeriodic); retry > 0 {
				repair.scheduleAfter(retry)
			}
		case <-subscription.ctx.Done():
			sm.logger.WithField("subscription_id", subscription.subscriptionID).
				Debug("Subscription context cancelled")
			return
		case <-sm.ctx.Done():
			sm.logger.WithField("subscription_id", subscription.subscriptionID).
				Debug("SubscriptionManager context cancelled")
			return
		}
	}
}

func (sm *SubscriptionManager) runRecoveryBulkSync(
	subscription *Subscription,
	source informer.Source,
) bool {
	sm.performBulkSyncCycle(subscription, source, "recovery")
	if subscription.ctx.Err() != nil {
		return false
	}
	sm.transitionSubscription(subscription, STATE_LIVE, "Recovery bulk sync completed", LIVE)
	return true
}
