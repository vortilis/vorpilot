// Package subscription - SubscriptionManager event handler for InformerPool integration
//
// Contains:
// - subscriptionEventHandler struct - the event handler for informer integration
// - OnAdd() / OnUpdate() / OnDelete() - handle informer events
// - sendEventToSubscription() - sends an event, taking the bulk sync phase and deduplication into account
//
// The filter predicate is applied through SubscriptionManager.applyMatchTransition
// (filter_transition.go) — it also synthesizes DELETED on filter-exit
// and rewrites MODIFIED→ADDED on filter-entry.
//
// Refactoring 2026-01-30: extracted from manager_subscribe.go (>700 lines)
package subscription

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/client-go/tools/cache"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/internal/observability/perf"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// INFORMER EVENT HANDLER (for InformerPool integration)
// ============================================================================

// subscriptionEventHandler implements informer.ResourceEventHandler for InformerPool integration.
type subscriptionEventHandler struct {
	subscription *Subscription
	manager      *SubscriptionManager

	// Per-subscription error tracking
	errorStartTime time.Time                   // Time of the first error (to compute downtime)
	lastErrorCode  scoutv1.ErrorInfo_ErrorCode // Last error code (context for RECONNECTED)
	lastErrorCause error                       // Typed cause retained for actionable timeout diagnostics
	lastRetryTime  time.Time                   // Time of the last retry attempt (for the sliding window timeout)
	errorMutex     sync.RWMutex                // Mutex for all error episode fields above

	// The source binding (subscription_swap.go) this handler
	// serves, and whether the subscription has moved to another source since.
	// A retired handler's callbacks — client-go's snapshot and events in
	// flight after RemoveEventHandler — are dropped. retired is set under
	// errorMutex and actMu, so an error callback either acts before the
	// retirement or not at all.
	generation uint64
	retired    atomic.Bool
	// actMu serializes what an error episode does to the stream (the ERROR
	// event and state, the timeout close, RECONNECTED) with the retirement.
	actMu sync.Mutex
}

// OnAdd is called when a new object is added to the informer cache.
func (h *subscriptionEventHandler) OnAdd(obj any) {
	event := ResourceEvent{
		Type:   "ADDED",
		Object: obj,
	}
	h.sendEventToSubscription(event)
}

// OnUpdate is called when an object in the informer cache is updated.
func (h *subscriptionEventHandler) OnUpdate(oldObj, newObj any) {
	event := ResourceEvent{
		Type:   "MODIFIED",
		Object: newObj,
	}
	h.sendEventToSubscription(event)
}

// OnDelete is called when an object is removed from the informer cache.
func (h *subscriptionEventHandler) OnDelete(obj any) {
	// Debug: log OnDelete invocation
	h.manager.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": h.subscription.subscriptionID,
		"obj_type":        fmt.Sprintf("%T", obj),
	}).Debug("OnDelete called")

	// Handle DeletedFinalStateUnknown wrapper
	// This happens when informer cache is out of sync (e.g., after reconnect)
	actualObj := obj
	if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		h.manager.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": h.subscription.subscriptionID,
			"tombstone_key":   tombstone.Key,
		}).Debug("OnDelete: unwrapping tombstone")
		if tombstone.Obj == nil {
			h.manager.logger.TypedWarn(logpkg.LogTypeSubscription,
				"received DeletedFinalStateUnknown with nil object, skipping event")
			return
		}
		actualObj = tombstone.Obj
	}

	// Extract resource identity for logging: from metadata, since a stored
	// compact object arrives undecoded and must not be written to.
	resourceNamespace, resourceName := extractNamespaceName(actualObj)
	h.manager.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": h.subscription.subscriptionID,
		"resource_name":   resourceName,
		"namespace":       resourceNamespace,
	}).Debug("OnDelete: sending DELETED event")

	event := ResourceEvent{
		Type:   "DELETED",
		Object: actualObj,
	}
	h.sendEventToSubscription(event)
}

// WantsStoredObjects: the handler takes compact cached objects undecoded.
// It never writes to one, and decodes it only to evaluate a
// label or field selector (let go at once; a registration's replay is buffered
// unchecked and checked only where it is sent) or to send it: a bulk
// buffer holds
// the cache's own objects, and the drain or the live path decodes them.
func (h *subscriptionEventHandler) WantsStoredObjects() {}

// DeclinesResync: a resync redelivers what was sent, and the
// periodic repair (subscription_repair.go) already sends a subscription
// without filters (filters nil: the request names no label or field selector
// and no namespace) whatever it never got. One with filters keeps the resync:
// the repair does not check objects it never sent (that would decode the whole
// cache), and an object that entered the filter through a lost event comes
// back only with the resync. repairInterval and filters are set before the
// handler is registered and never change, so the answer is the same at every
// registration (swap, revive).
func (h *subscriptionEventHandler) DeclinesResync() bool {
	return h.subscription.repairInterval > 0 && h.subscription.filters == nil
}

// sendEventToSubscription sends an event to the subscription, taking the bulk sync phase into account.
func (h *subscriptionEventHandler) sendEventToSubscription(event ResourceEvent) {
	if h.subscription.ctx.Err() != nil || h.retired.Load() {
		return
	}
	event.SourceGeneration = h.generation
	if informer.IsStored(event.Object) {
		if h.storedAlreadySent(event) {
			return
		}
		// Outside the initial send the event goes out now: decode it once,
		// for the filters and the stream alike.
		if !h.subscription.bulkSyncPhase.Load() {
			decoded, ok := decodedForSend(event, h.subscription.resourceType, decodeLive)
			if !ok {
				uid, _ := h.manager.extractUIDAndRV(event.Object)
				recordDrop(h.subscription, dropPathLive, uid)
				return
			}
			event = decoded
		}
	}
	// A registration's replay is buffered unchecked when the check would decode
	// the object: the bulk sync that follows clears it, so the
	// check would decode the whole cache for nothing. Whatever of it is sent —
	// the drain of an event that slipped in after the clear, sendReplay on a
	// source in error — is checked there (TransitionApplied unset).
	replay := h.uncheckedReplay(event)
	if !replay {
		var send bool
		if event, send = h.applyTransition(event); !send {
			return
		}
	}
	if h.bufferBulkEvent(event) {
		return
	}
	if replay {
		var send bool
		if event, send = h.applyTransition(event); !send {
			return
		}
	}
	h.sendLiveEvent(event)
}

// uncheckedReplay reports a replay event whose filter check would decode it: a
// stored object and a selector that needs the object. A check on metadata
// costs nothing and runs at once, keeping the replay buffer to what may match.
func (h *subscriptionEventHandler) uncheckedReplay(event ResourceEvent) bool {
	if !h.subscription.replayOnly.Load() || !informer.IsStored(event.Object) {
		return false
	}
	filters := h.subscription.GetResourceFilters()
	return filters != nil && filters.NeedsObject()
}

// storedAlreadySent drops, before any decoding, a stored object the
// subscription has sent (or prepopulate recorded for the chunks) at the same
// resourceVersion: the replay of a synced informer during the initial send, a
// resync (only a subscription that keeps it, DeclinesResync), a relist after
// revive. The filters' verdict is the one the object had when it was
// recorded — same version, same object — so nothing changes for the client.
// DELETED always goes on.
func (h *subscriptionEventHandler) storedAlreadySent(event ResourceEvent) bool {
	if event.Type == "DELETED" {
		return false
	}
	uid, resourceVersion := h.manager.extractUIDAndRV(event.Object)
	if uid == "" {
		return false
	}
	return h.liveEventAlreadySent(uid, resourceVersion)
}

func (h *subscriptionEventHandler) applyTransition(event ResourceEvent) (ResourceEvent, bool) {
	uid, _ := h.manager.extractUIDAndRV(event.Object)
	transformed, send := h.manager.applyMatchTransition(h.subscription, uid, event)
	transformed.TransitionApplied = true
	return transformed, send
}

func (h *subscriptionEventHandler) bufferBulkEvent(event ResourceEvent) bool {
	if !h.subscription.bulkSyncPhase.Load() {
		return false
	}
	if !h.subscription.acceptingEvents.Load() {
		h.manager.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": h.subscription.subscriptionID, "event_type": event.Type,
		}).Debug("Race condition window: event during buffer processing, forwarding to LIVE deduplication")
		return false
	}
	uid, _ := h.manager.extractUIDAndRV(event.Object)
	if uid == "" {
		return true
	}
	evicted, taken := h.subscription.hybridBuffer.TryPush(uid, event)
	if !taken {
		return false // the drain has taken the buffer: send it live
	}
	// An eviction from a buffer holding only a registration's replay loses
	// nothing: the bulk sync clears the replay and sends its snapshot. On a
	// source in error no bulk sync follows: sendReplay sends
	// the cache instead of a replay that lost part of itself.
	if evicted != "" && h.subscription.replayOnly.Load() {
		h.subscription.replayEvicted.Store(true)
	} else if evicted != "" {
		h.manager.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": h.subscription.subscriptionID,
		}).Info("HybridBuffer hard limit, oldest UID dropped")
		recordDrop(h.subscription, dropPathBulkBuffer, evicted)
	}
	if h.subscription.hybridBuffer.IsBackpressured() {
		h.manager.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": h.subscription.subscriptionID,
			"buffered_uids":   h.subscription.hybridBuffer.Len(),
		}).Debug("HybridBuffer backpressure active")
	}
	h.recordBufferedEvent(event.Type)
	return true
}

func (h *subscriptionEventHandler) recordBufferedEvent(eventType string) {
	h.subscription.metricsMutex.Lock()
	defer h.subscription.metricsMutex.Unlock()
	h.subscription.bulkSyncMetrics.BufferedEventsCount++
	switch eventType {
	case "ADDED":
		h.subscription.bulkSyncMetrics.BufferedAdded++
	case "MODIFIED":
		h.subscription.bulkSyncMetrics.BufferedModified++
	case "DELETED":
		h.subscription.bulkSyncMetrics.BufferedDeleted++
	}
	currentSize := int64(h.subscription.hybridBuffer.Len())
	if currentSize > h.subscription.bulkSyncMetrics.MaxBufferSize {
		h.subscription.bulkSyncMetrics.MaxBufferSize = currentSize
	}
	bufferCapacity := float64(h.manager.lifecycleConfig.Subscription.EventBufferSize)
	usagePercent := float64(currentSize) / bufferCapacity * 100.0
	if bufferCapacity > 0 && usagePercent > h.subscription.bulkSyncMetrics.MaxBufferUsagePercent {
		h.subscription.bulkSyncMetrics.MaxBufferUsagePercent = usagePercent
	}
}

func (h *subscriptionEventHandler) sendLiveEvent(event ResourceEvent) {
	uid, resourceVersion := h.manager.extractUIDAndRV(event.Object)
	if event.Type != "DELETED" && h.liveEventAlreadySent(uid, resourceVersion) {
		return
	}
	// Whatever was decided before, a stored object never leaves undecoded.
	event, ok := decodedForSend(event, h.subscription.resourceType, decodeLive)
	if !ok {
		recordDrop(h.subscription, dropPathLive, uid)
		return
	}
	// The pendingAdded mark goes on before the ADDED is queued: the event loop
	// may take the event at once, and a mark set after it would stay behind
	// (the repair would then send an object the client has as ADDED again).
	marked := event.Type == "ADDED" && uid != "" && resourceVersion != "" && h.markPendingAdded(uid, resourceVersion)
	if !h.subscription.TrySendEvent(event) {
		if marked {
			h.subscription.unmarkPendingAdded(uid, resourceVersion)
		}
		h.logDroppedLiveEvent(event.Type)
		recordDrop(h.subscription, dropPathLive, uid)
		return
	}
	h.subscription.sentMutex.Lock()
	defer h.subscription.sentMutex.Unlock()
	// A handler of a source the subscription has left records nothing: the
	// loop drops its event, and the new source's bulk sync reset sentObjects
	// (and the marks) under this lock after the generation moved.
	if h.generation != h.subscription.sourceGeneration.Load() {
		return
	}
	if event.Type == "DELETED" {
		delete(h.subscription.sentObjects, uid)
		h.subscription.clearPendingAddedLocked(uid)
		return
	}
	namespace, name := extractNamespaceName(event.Object)
	h.subscription.sentObjects[uid] = sentRecord{
		resourceVersion: resourceVersion, namespace: namespace, name: name,
	}
}

// markPendingAdded marks the ADDED about to be queued; a handler of a source
// the subscription has left marks nothing (its event is dropped).
func (h *subscriptionEventHandler) markPendingAdded(uid, resourceVersion string) bool {
	h.subscription.sentMutex.Lock()
	defer h.subscription.sentMutex.Unlock()
	if h.generation != h.subscription.sourceGeneration.Load() {
		return false
	}
	h.subscription.markPendingAddedLocked(uid, resourceVersion)
	return true
}

func (h *subscriptionEventHandler) liveEventAlreadySent(uid, resourceVersion string) bool {
	h.subscription.sentMutex.RLock()
	record, exists := h.subscription.sentObjects[uid]
	h.subscription.sentMutex.RUnlock()
	if !exists || shouldSend(resourceVersion, record.resourceVersion) {
		return false
	}
	h.subscription.metricsMutex.Lock()
	h.subscription.bulkSyncMetrics.DeduplicatedEvents++
	h.subscription.metricsMutex.Unlock()
	h.manager.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": h.subscription.subscriptionID,
		"uid":             uid, "resource_version": resourceVersion,
	}).Debug("Deduplicated live event")
	return true
}

func (h *subscriptionEventHandler) logDroppedLiveEvent(eventType string) {
	h.subscription.GetStats().IncrementEventsDropped()
	now := time.Now().UnixMilli()
	last := h.subscription.lastDropWarnTime.Load()
	if now-last <= dropWarnRateLimitMs || !h.subscription.lastDropWarnTime.CompareAndSwap(last, now) {
		return
	}
	h.manager.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": h.subscription.subscriptionID, "event_type": eventType,
		"events_dropped": h.subscription.GetStats().GetEventsDropped(),
	}).Warn("Event dropped: channel full or closed (rate-limited log)")
}

// decodePath is where decodedForSend runs.
type decodePath uint8

const (
	// decodeLive: one event as client-go delivers it to every subscription of
	// the informer at once — the decode is shared (informer.DecodedShared).
	decodeLive decodePath = iota
	// decodeReplay, decodeDrain: one subscription's own list (sendReplay, the
	// initial send's buffer); no other subscription decodes the same object
	// at the same moment, so each decodes its own.
	decodeReplay
	decodeDrain
)

// decodedForSend decodes a stored object before it reaches the event channel
// or the stream. On the live path the result is shared with the
// informer's other subscriptions and must only be read (StoredObjectHandler's
// contract). A DELETED whose object fails to decode still removes the row: it
// goes on with the object's identity. Any other event that fails is not sent
// (false); the caller records the drop for repair. Each decode counts for
// resource (scout_event_object_copies_total).
func decodedForSend(event ResourceEvent, resource string, path decodePath) (ResourceEvent, bool) {
	if !informer.IsStored(event.Object) {
		return event, true
	}
	var decoded interface{}
	if path == decodeLive {
		shared := informer.DecodedShared(event.Object)
		countSharedDecode(resource, shared)
		if !shared.Failed() {
			decoded = shared.Object
		}
	} else {
		stage := perf.CopyStageSendReplay
		if path == decodeDrain {
			stage = perf.CopyStageSendDrain
		}
		perf.EventObjectCopies.WithLabelValues(resource, perf.CopyConsumerSubscription, stage).Inc()
		decoded = informer.Decoded(event.Object)
	}
	if decoded != nil {
		event.Object = decoded
		return event, true
	}
	if event.Type == "DELETED" {
		if identity := informer.MetaOnly(event.Object); identity != nil {
			event.Object = identity
			return event, true
		}
	}
	return event, false
}

// countSharedDecode counts what a live decode cost this subscription: its own
// decode (send, decode_failed) or another's (shared, shared_failed).
func countSharedDecode(resource string, shared informer.SharedDecode) {
	stage := perf.CopyStageShared
	switch failed := shared.Failed(); {
	case shared.Decoded && failed:
		stage = perf.CopyStageDecodeFailed
	case shared.Decoded:
		stage = perf.CopyStageSend
	case failed:
		stage = perf.CopyStageSharedFailed
	}
	perf.EventObjectCopies.WithLabelValues(resource, perf.CopyConsumerSubscription, stage).Inc()
	if shared.Collected {
		perf.EventObjectCopies.WithLabelValues(resource, perf.CopyConsumerSubscription, perf.CopyStageCollected).Inc()
	}
}
