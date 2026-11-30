// Package subscription - SubscriptionManager bulk sync operations
//
// Contains:
// - performBulkSyncCycle() - the single method for initial/recovery bulk sync
// - performBulkSync() - the main bulk sync method (chunked send)
// - processChunk() - handles one chunk of objects
// - sendBulkSyncEvent() - sends BULK_SYNC_START/END events
// - prepopulateSentObjectsBatch() - batch prepopulate, a guard against a fast relist
// - logBulkSyncMetrics() - logs the bulk sync metrics
// - extractUIDAndRV() - extracts the UID and ResourceVersion from a K8s object
package subscription

import (
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"vortilis.com/vorpilot/internal/core/types"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// BULK SYNC OPERATIONS
// ============================================================================

// performBulkSync runs a bulk sync of the objects in the informer cache, in chunks.
//
// deliveredUIDs is populated with every UID successfully delivered to the client
// in this cycle (both from chunked send and from the HybridBuffer drain — drain
// is invoked by the caller AFTER performBulkSync returns). Used by the
// diff-prune step in performBulkSyncCycle to compute
// `preResyncUIDs \ deliveredUIDs` → synthetic DELETED for pruned UIDs.
func (sm *SubscriptionManager) performBulkSync(subscription *Subscription, objects bulkObjects, deliveredUIDs map[string]struct{}) {
	startTime := time.Now()

	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": subscription.subscriptionID,
		"cluster":         subscription.clusterName,
		"resource_type":   subscription.resourceType,
		"namespace":       subscription.namespace,
	}).Debug("Starting chunked bulk sync")

	if objects.snapshot.Missing() {
		sm.logger.WithField("subscription_id", subscription.subscriptionID).
			Warn("No objects in cache during bulk sync")
		return
	}

	// The cycle's one snapshot: walked = every cached object,
	// sent from objects.count() — the selector-matching ones when filtered.
	totalObjects := objects.snapshot.Len()
	toSend := objects.count()
	config := subscription.GetConfig()
	chunkSize := config.BulkSyncChunkSize
	maxChunks := config.BulkSyncMaxChunks

	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": subscription.subscriptionID,
		"total_objects":   totalObjects,
		"chunk_size":      chunkSize,
		"max_chunks":      maxChunks,
	}).Debug("Retrieved objects from cache for chunked bulk sync")

	// Check the limits (on what is sent: with a selector, the matching objects)
	expectedChunks := (toSend + chunkSize - 1) / chunkSize // Round up
	if expectedChunks > maxChunks {
		sm.logger.WithFields(map[string]any{
			"subscription_id":   subscription.subscriptionID,
			"total_objects":     toSend,
			"expected_chunks":   expectedChunks,
			"max_chunks":        maxChunks,
			"objects_will_send": maxChunks * chunkSize,
		}).Warn("Too many objects for bulk sync, limiting to max chunks")
		toSend = maxChunks * chunkSize // Cut to the limit
	}

	// Send the objects in chunks; a chunk is decoded only when it is sent.
	sent := 0
	totalChunks := (toSend + chunkSize - 1) / chunkSize
	lastChunkSize := 0

	for chunkIndex := 0; chunkIndex < totalChunks; chunkIndex++ {
		// Check that the subscription is still active
		select {
		case <-subscription.ctx.Done():
			sm.logger.WithField("subscription_id", subscription.subscriptionID).
				Debug("Subscription cancelled during bulk sync chunk processing")
			return
		default:
		}

		start := chunkIndex * chunkSize
		end := start + chunkSize
		if end > toSend {
			end = toSend
		}

		chunk := objects.chunk(start, end)
		lastChunkSize = len(chunk)
		chunkSent := sm.processChunk(subscription, chunk, chunkIndex+1, totalChunks, deliveredUIDs)
		sent += chunkSent

		// DISABLED: a pause between chunks creates a race with relist.
		// Problem: the informer may relist between chunks, when sentObjects is
		// not yet filled for the objects of the next chunk. That causes duplicates.
		// Solution: no sleep, so sentObjects is filled without a break.
		// The burst load for 1000-5000 objects is not critical (bulk sync ~100ms).
		// if chunkIndex < totalChunks-1 {
		// 	time.Sleep(10 * time.Millisecond)
		// }
	}

	sm.completeBulkSync(subscription, startTime, totalObjects, sent, totalChunks, chunkSize, lastChunkSize)
}

func (sm *SubscriptionManager) completeBulkSync(
	subscription *Subscription,
	startTime time.Time,
	totalObjects, sent, totalChunks, chunkSize, lastChunkSize int,
) {
	duration := time.Since(startTime)
	subscription.GetStats().UpdateBulkSyncStats(
		int64(totalChunks),
		int64(sent),
		duration.Milliseconds(),
		lastChunkSize,
	)
	countBulkSync(subscription.resourceType, totalObjects, sent, duration)

	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": subscription.subscriptionID,
		"total_objects":   totalObjects,
		"sent_objects":    sent,
		"chunks_sent":     totalChunks,
		"chunk_size":      chunkSize,
		"duration_ms":     duration.Milliseconds(),
		"objects_per_sec": float64(sent) / duration.Seconds(),
	}).Debug("Chunked bulk sync completed")
}

// processChunk handles one chunk of objects.
//
// deliveredUIDs is populated with every uid successfully sent to the stream.
// Used by diff-prune to compute pruned UIDs.
// Callers MUST allocate a fresh map per bulk-sync cycle (passed by reference).
func (sm *SubscriptionManager) processChunk(subscription *Subscription, chunk []any, chunkNum, totalChunks int, deliveredUIDs map[string]struct{}) int {
	sm.logger.WithFields(map[string]any{
		"subscription_id": subscription.subscriptionID,
		"chunk_num":       chunkNum,
		"total_chunks":    totalChunks,
		"chunk_objects":   len(chunk),
	}).Debug("Processing bulk sync chunk")

	sent := 0
	for _, obj := range chunk {
		// Check that the subscription is still active
		select {
		case <-subscription.ctx.Done():
			return sent
		default:
		}

		// Create an event for each object
		event := ResourceEvent{
			Type:      "ADDED",
			Object:    obj,
			Timestamp: time.Now(),
			IsBulk:    true, // A bulk sync event — drives "bulk_filter_exit" log reason
		}

		// Extract UID/RV once — reused by applyMatchTransition and the sentObjects write
		uid, rv := sm.extractUIDAndRV(obj)

		// Filter-exit synthesis — same helper as live paths.
		// event.IsBulk=true → log reason "bulk_filter_exit" (vs "filter_exit").
		// MODIFIED→ADDED entry branch is unreachable here (event.Type == "ADDED" always).
		//
		// CORRECTNESS: prepopulateSentObjectsBatch now only
		// inserts SELECTOR-MATCHING objects into sentObjects, so:
		//   - matching obj  → wasSent=true,  matchesNow=true  → pass through ADDED
		//   - non-matching  → wasSent=false, matchesNow=false → drop (never-matched)
		// This avoids spuriously synthesizing DELETED for unfiltered cache objects
		// that the subscription's selector excludes (would emit N×DELETED for
		// every bulk sync on a 10k-cluster with 100-pod selector).
		transformed, send := sm.applyMatchTransition(subscription, uid, event)
		if !send {
			continue
		}
		event = transformed

		sm.updateBulkSentRecord(subscription, uid, rv, event)

		// Send the event straight to the gRPC stream (synchronously)
		if err := sm.sendEventToStream(subscription, event); err != nil {
			sm.logger.WithFields(map[string]any{
				"subscription_id": subscription.subscriptionID,
				"chunk_num":       chunkNum,
				"error":           err.Error(),
			}).Warn("Failed to send chunk object, continuing with next")
			// sentObjects is already written: the repair will send the object again
			recordDrop(subscription, dropPathSendError, uid)
			continue
		}
		sent++

		// Track delivery for diff-prune.
		// Synthetic DELETED filter-exit events DO NOT count as "delivering" the UID:
		// the UID is being removed from the client, not delivered. Skip those so
		// they're (correctly) eligible for diff-prune in the unlikely edge case
		// that they re-appear in preResyncUIDs.
		if uid != "" && event.Type != "DELETED" {
			deliveredUIDs[uid] = struct{}{}
		}
	}

	sm.logger.WithFields(map[string]any{
		"subscription_id": subscription.subscriptionID,
		"chunk_num":       chunkNum,
		"chunk_sent":      sent,
		"chunk_size":      len(chunk),
	}).Debug("Chunk processed successfully")

	return sent
}

func (sm *SubscriptionManager) updateBulkSentRecord(
	subscription *Subscription,
	uid, resourceVersion string,
	event ResourceEvent,
) {
	if uid == "" {
		return
	}
	if event.Type == "DELETED" {
		subscription.sentMutex.Lock()
		delete(subscription.sentObjects, uid)
		subscription.clearPendingAddedLocked(uid)
		subscription.sentMutex.Unlock()
		return
	}
	if resourceVersion == "" {
		return
	}
	subscription.sentMutex.Lock()
	subscription.clearPendingAddedLocked(uid) // the client has the object from the bulk sync
	if oldRecord, exists := subscription.sentObjects[uid]; exists &&
		oldRecord.resourceVersion != resourceVersion {
		subscription.metricsMutex.Lock()
		subscription.bulkSyncMetrics.PrepopulateRVMismatches++
		subscription.metricsMutex.Unlock()
	}
	namespace, name := extractNamespaceName(event.Object)
	subscription.sentObjects[uid] = sentRecord{
		resourceVersion: resourceVersion, namespace: namespace, name: name,
	}
	subscription.sentMutex.Unlock()
}

// sendBulkSyncEvent sends a BULK_SYNC_START or BULK_SYNC_END event.
func (sm *SubscriptionManager) sendBulkSyncEvent(subscription *Subscription, eventType string) error {
	// Create an event with an empty object but a special type
	event := ResourceEvent{
		Type:      eventType,
		Object:    nil,
		Timestamp: time.Now(),
	}

	return sm.sendEventToStream(subscription, event)
}

// ============================================================================
// DEDUPLICATION & PREPOPULATE
// ============================================================================

// prepopulateSentObjectsBatch performs a batch write of SELECTOR-MATCHING cached
// objects to sentObjects map for deduplication during bulk sync.
// Version dedup protects against race conditions.
//
// CRITICAL: selector filter applied here. The InformerPool
// shares informers across subscriptions with different selectors (key =
// cluster/namespace/resourceType[/identityKey]), so ListCachedObjects() returns
// the UNFILTERED cache — every pod in the namespace, not just those matching
// this subscription's selector. Without this guard:
//   - prepopulate would mark ALL cached objects as wasSent=true,
//   - processChunk's applyMatchTransition would see wasSent=true & matchesNow=false
//     for every non-matching object → synthesize spurious DELETED tombstones,
//   - clients on a 10k-pod cluster with a 100-pod selector would receive
//     ~9900 synthetic DELETED events per bulk-sync cycle.
//
// With this guard: non-matching objects stay out of sentObjects (wasSent=false),
// and processChunk's applyMatchTransition correctly drops them via the
// !matchedBefore && !matchesNow branch — the never-matched case.
//
// NOTE: Reuses existing sentObjects (map[string]sentRecord) and sentMutex.
// sentRecord stores {resourceVersion, namespace, name}.
//
// One snapshot serves the whole cycle, and nothing of it is
// held decoded. The identity comes from the snapshot's metadata; namespace and
// resourceVersion filters are decided from it too. Only label and field
// selectors need the object: it is decoded to evaluate them and let go, and
// the cycle keeps the matching indices — performBulkSync decodes chunk by
// chunk, so a matching object is decoded twice. A non-matching one is never
// needed again (applyMatchTransition drops it: not sent, not matching).
func (sm *SubscriptionManager) prepopulateSentObjectsBatch(
	subscription *Subscription,
	snapshot informer.CacheSnapshot,
) bulkObjects {
	startTime := time.Now()

	// Selector filter — see function-level comment for the spurious-DELETED bug.
	// nil filters → no selector → all objects match.
	filters := subscription.GetResourceFilters()
	objects := bulkObjects{snapshot: snapshot, filtered: filters != nil}

	// Decoding and filtering run before sentMutex is taken: the subscription's
	// event handler reads sentObjects under it (applyMatchTransition), and a
	// handler blocked here would hold up a revive waiting for its dispatch.
	type uidRecord struct {
		uid    string
		record sentRecord
	}
	records := make([]uidRecord, 0, snapshot.Len())
	for i := 0; i < snapshot.Len(); i++ {
		uid, rv, ns, name := snapshot.Meta(i)
		if filters != nil {
			matches := filters.NeedsObject() && snapshotObjectMatches(filters, snapshot, i) ||
				!filters.NeedsObject() && filters.MatchesMeta(ns, name, rv)
			if !matches {
				// Skip non-matching objects so processChunk's applyMatchTransition
				// correctly treats them as "never sent" (drop via never-matched branch).
				continue
			}
			// Sent even without an identity, as before: only dedup needs one.
			objects.matched = append(objects.matched, i)
		}
		if uid == "" || rv == "" {
			continue
		}
		// namespace/name populated for diff-prune tombstone synthesis.
		records = append(records, uidRecord{uid, sentRecord{resourceVersion: rv, namespace: ns, name: name}})
	}
	subscription.sentMutex.Lock()
	for _, r := range records {
		subscription.sentObjects[r.uid] = r.record
		subscription.clearPendingAddedLocked(r.uid) // the chunks send the object
	}
	subscription.sentMutex.Unlock()
	matched := len(records)

	duration := time.Since(startTime)

	// Record metrics — PrepopulateObjectsCount tracks COUNT INSERTED (matching),
	// not total cache size, so the metric reflects what's actually tracked for dedup.
	subscription.metricsMutex.Lock()
	subscription.bulkSyncMetrics.PrepopulateObjectsCount = int64(matched)
	subscription.bulkSyncMetrics.PrepopulateDuration = duration
	subscription.metricsMutex.Unlock()

	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id":    subscription.subscriptionID,
		"cache_size":         snapshot.Len(),
		"prepopulated_count": matched,
		"duration_ms":        duration.Milliseconds(),
	}).Debug("Pre-populated sentObjects from cache (batch mode, selector-filtered)")
	return objects
}

// snapshotObjectMatches decodes snapshot object i to evaluate the selectors
// that read the object; the decoded copy is let go on return.
func snapshotObjectMatches(filters *ResourceFilters, snapshot informer.CacheSnapshot, i int) bool {
	obj := snapshot.Object(i)
	return obj != nil && filters.MatchesEvent(ResourceEvent{Type: "ADDED", Object: obj})
}

// bulkObjects is what a bulk sync cycle sends: the snapshot
// — all of it without filters, else the matching indices — decoded chunk by
// chunk, so the list never sits decoded at once.
type bulkObjects struct {
	snapshot informer.CacheSnapshot
	matched  []int
	filtered bool
}

func (b bulkObjects) count() int {
	if b.filtered {
		return len(b.matched)
	}
	return b.snapshot.Len()
}

// chunk returns objects [start, end); a snapshot object that fails to decode
// is left out.
func (b bulkObjects) chunk(start, end int) []any {
	out := make([]any, 0, end-start)
	for i := start; i < end; i++ {
		index := i
		if b.filtered {
			index = b.matched[i]
		}
		if obj := b.snapshot.Object(index); obj != nil {
			out = append(out, obj)
		}
	}
	return out
}

// ============================================================================
// METRICS & LOGGING
// ============================================================================

// logBulkSyncMetrics logs the final metrics of a two-phase bulk sync.
func (sm *SubscriptionManager) logBulkSyncMetrics(subscription *Subscription) {
	subscription.metricsMutex.RLock()
	m := subscription.bulkSyncMetrics
	subscription.metricsMutex.RUnlock()

	// Step 1: common fields (the same for both buffer types)
	fields := map[string]any{
		"subscription_id": subscription.subscriptionID,

		// Timing
		"bulk_sync_duration_ms":         m.BulkSyncDuration.Milliseconds(),
		"buffer_processing_duration_ms": m.BufferProcessingDuration.Milliseconds(),

		// Buffered events
		"buffered_events_total": m.BufferedEventsCount,
		"buffered_added":        m.BufferedAdded,
		"buffered_modified":     m.BufferedModified,
		"buffered_deleted":      m.BufferedDeleted,

		// Post-bulk processing
		"deferred_events_sent": m.DeferredEventsSent,
		"deduplicated_events":  m.DeduplicatedEvents,

		// Health
		"max_buffer_size":      m.MaxBufferSize,
		"buffer_capacity":      m.BufferCapacity,
		"max_buffer_usage_pct": m.MaxBufferUsagePercent,

		// Prepopulate metrics (a guard against a fast relist)
		"prepopulate_objects_count": m.PrepopulateObjectsCount,
		"prepopulate_duration_ms":   m.PrepopulateDuration.Milliseconds(),
		"prepopulate_rv_mismatches": m.PrepopulateRVMismatches,
	}

	// Step 2: buffer-specific fields (HybridBuffer)
	if subscription.hybridBuffer != nil {
		_, compressed, bpHits, dropped, drains := subscription.hybridBuffer.Stats()
		fields["buffer_type"] = "hybrid"
		fields["updates_compressed"] = compressed
		fields["backpressure_hits"] = bpHits
		fields["uids_dropped"] = dropped
		fields["drain_count"] = drains
	}

	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, fields).Debug("Bulk sync phase metrics")
}

// ============================================================================
// UNIFIED BULK SYNC CYCLE
// ============================================================================

// performBulkSyncCycle runs a full bulk sync cycle for the initial/recovery cases.
//
// The single method, called from the main event loop goroutine (subscriptionEventHandler).
// All calls are serialized — concurrent cycles are impossible. There is no
// periodic full bulk sync: the repair replaced it (subscription_repair.go).
//
// trigger: "initial", "recovery"
//
// Steps:
//
//  1. bulkSyncPhase.Store(true)
//  2. hybridBuffer.Clear() + ResetStats()
//  3. acceptingEvents.Store(true)
//  4. Reset sentObjects (clean slate)
//  5. Reset bulkSyncMetrics
//  6. Init metrics (StartTime, BufferCapacity)
//  7. prepopulateSentObjectsBatch()
//  8. BULK_SYNC_START
//  9. performBulkSync()
//     9a. ctx check
//  10. BULK_SYNC_END
//  11. acceptingEvents.Store(false)
//  12. Drain HybridBuffer with dedup
//  13. ctx-aware grace period
//  14. logBulkSyncMetrics()
//  15. bulkSyncPhase.Store(false)
//
// The state transition (→ LIVE) is done by the CALLER, not inside this method.
func (sm *SubscriptionManager) performBulkSyncCycle(
	subscription *Subscription,
	source informer.Source,
	trigger string,
) {
	cycleStart := time.Now()
	// Queued events go out before the snapshot: one sent after it could undo
	// the cycle (an older version, a row the cycle pruned).
	sm.drainQueuedEvents(subscription)
	preResyncUIDs := sm.initializeBulkSyncCycle(subscription, trigger)
	// One snapshot for the cycle; events after it are buffered,
	// since acceptingEvents is already set.
	objects := sm.prepopulateSentObjectsBatch(subscription, informer.TakeSnapshot(source))
	if err := sm.sendBulkSyncEvent(subscription, "BULK_SYNC_START"); err != nil {
		sm.failBulkSyncCycle(subscription, trigger, cycleStart, err, false, "BULK_SYNC_START")
		return
	}
	deliveredUIDs := make(map[string]struct{}, len(preResyncUIDs)+128)
	sm.performBulkSync(subscription, objects, deliveredUIDs)
	if subscription.ctx.Err() != nil {
		subscription.acceptingEvents.Store(false)
		subscription.bulkSyncPhase.Store(false)
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.subscriptionID, "trigger": trigger,
		}).Debug("Bulk sync cycle aborted: subscription context cancelled")
		return
	}
	if err := sm.sendBulkSyncEvent(subscription, "BULK_SYNC_END"); err != nil {
		sm.failBulkSyncCycle(subscription, trigger, cycleStart, err, true, "BULK_SYNC_END")
		return
	}
	if !sm.drainBulkSyncBuffer(subscription, trigger, deliveredUIDs) {
		return
	}
	if !sm.pruneBulkSyncUIDs(subscription, trigger, preResyncUIDs, deliveredUIDs) {
		return
	}
	gracePeriod := sm.lifecycleConfig.Subscription.PostBulkGracePeriod
	if gracePeriod > 0 {
		select {
		case <-time.After(gracePeriod):
		case <-subscription.ctx.Done():
		}
	}

	sm.logBulkSyncMetrics(subscription)
	subscription.bulkSyncPhase.Store(false)
	bulkSyncCycleTotal.WithLabelValues(trigger, "success").Inc()
	cycleDuration := time.Since(cycleStart)
	bulkSyncCycleDuration.WithLabelValues(trigger, "success").Observe(cycleDuration.Seconds())

	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": subscription.subscriptionID,
		"trigger":         trigger,
		"cycle_duration":  cycleDuration,
		"grace_period_ms": gracePeriod.Milliseconds(),
	}).Debug("Bulk sync cycle completed")
}

func (sm *SubscriptionManager) initializeBulkSyncCycle(
	subscription *Subscription,
	trigger string,
) map[string]sentRecord {
	// Bulk sync sends everything again: losses before it need no repair, and
	// losses during it (eviction from the HybridBuffer) are marked again.
	subscription.takeDirty()
	subscription.bulkSyncPhase.Store(true)
	subscription.replayOnly.Store(false) // what the buffer takes from here on is sent
	subscription.hybridBuffer.Clear()
	subscription.hybridBuffer.ResetStats()
	subscription.acceptingEvents.Store(true)
	subscription.sentMutex.RLock()
	previous := make(map[string]sentRecord, len(subscription.sentObjects))
	for uid, record := range subscription.sentObjects {
		previous[uid] = record
	}
	subscription.sentMutex.RUnlock()
	subscription.sentMutex.Lock()
	subscription.sentObjects = make(map[string]sentRecord)
	subscription.pendingAdded = nil
	subscription.sentMutex.Unlock()
	bufferSize := sm.lifecycleConfig.Subscription.EventBufferSize
	subscription.metricsMutex.Lock()
	subscription.bulkSyncMetrics = types.BulkSyncPhaseMetrics{
		BulkSyncStartTime: time.Now(), BufferCapacity: int64(bufferSize),
	}
	subscription.metricsMutex.Unlock()
	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": subscription.subscriptionID, "trigger": trigger,
		"buffer_hard_limit": bufferSize, "buffer_soft_limit": bufferSize * 80 / 100,
	}).Debug("Starting bulk sync cycle")
	return previous
}

func (sm *SubscriptionManager) failBulkSyncCycle(
	subscription *Subscription,
	trigger string,
	cycleStart time.Time,
	err error,
	logMetrics bool,
	eventName string,
) {
	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": subscription.subscriptionID, "trigger": trigger, "error": err.Error(),
	}).Error("Failed to send " + eventName + ", cancelling subscription")
	subscription.acceptingEvents.Store(false)
	subscription.hybridBuffer.Clear()
	if logMetrics {
		sm.logBulkSyncMetrics(subscription)
	}
	subscription.bulkSyncPhase.Store(false)
	bulkSyncCycleTotal.WithLabelValues(trigger, "failed").Inc()
	bulkSyncCycleDuration.WithLabelValues(trigger, "failed").Observe(time.Since(cycleStart).Seconds())
	subscription.cancel()
}

func (sm *SubscriptionManager) drainBulkSyncBuffer(
	subscription *Subscription,
	trigger string,
	deliveredUIDs map[string]struct{},
) bool {
	subscription.metricsMutex.Lock()
	subscription.bulkSyncMetrics.BulkSyncEndTime = time.Now()
	subscription.bulkSyncMetrics.BulkSyncDuration =
		subscription.bulkSyncMetrics.BulkSyncEndTime.Sub(subscription.bulkSyncMetrics.BulkSyncStartTime)
	subscription.bulkSyncMetrics.BufferProcessingStart = time.Now()
	subscription.metricsMutex.Unlock()
	subscription.acceptingEvents.Store(false)
	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": subscription.subscriptionID,
		"trigger":         trigger,
		"buffer_len":      subscription.hybridBuffer.Len(),
	}).Debug("Processing HybridBuffer events from bulk sync phase")
	events := subscription.hybridBuffer.Drain()
	for _, event := range events {
		if subscription.ctx.Err() != nil {
			sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"subscription_id": subscription.subscriptionID, "trigger": trigger,
				"remaining_events": len(events),
			}).Debug("Buffer drain aborted: subscription context cancelled")
			return false
		}
		sm.processBufferedBulkEvent(subscription, event, deliveredUIDs)
	}
	subscription.metricsMutex.Lock()
	subscription.bulkSyncMetrics.BufferProcessingEnd = time.Now()
	subscription.bulkSyncMetrics.BufferProcessingDuration =
		subscription.bulkSyncMetrics.BufferProcessingEnd.Sub(subscription.bulkSyncMetrics.BufferProcessingStart)
	subscription.metricsMutex.Unlock()
	_, compressed, backpressureHits, dropped, _ := subscription.hybridBuffer.Stats()
	if compressed > 0 || dropped > 0 {
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.subscriptionID, "trigger": trigger,
			"events_sent": len(events), "updates_compressed": compressed,
			"backpressure_hits": backpressureHits, "uids_dropped": dropped,
		}).Debug("HybridBuffer drain complete")
	}
	return true
}

func (sm *SubscriptionManager) processBufferedBulkEvent(
	subscription *Subscription,
	event ResourceEvent,
	deliveredUIDs map[string]struct{},
) {
	if staleSourceEvent(subscription, event) { // buffered before a source swap
		return
	}
	uid, resourceVersion := sm.extractUIDAndRV(event.Object)
	event.IsBulk = true
	subscription.sentMutex.RLock()
	record, alreadySent := subscription.sentObjects[uid]
	subscription.sentMutex.RUnlock()
	// Delivered in this cycle (a chunk or an earlier drained event): the
	// client has the object. Otherwise a record is no proof it does — the live
	// handler writes its record when it queues an event during the drain — and
	// prune would remove the row: the event goes out, as ADDED.
	_, delivered := deliveredUIDs[uid]
	// A DELETED is never a duplicate, even at the version sent: a tombstone
	// carries the last stored state.
	if event.Type != "DELETED" && delivered && alreadySent && !shouldSend(resourceVersion, record.resourceVersion) {
		subscription.metricsMutex.Lock()
		subscription.bulkSyncMetrics.DeduplicatedEvents++
		subscription.metricsMutex.Unlock()
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.subscriptionID,
			"uid":             uid, "resource_version": resourceVersion,
		}).Debug("Deduplicated buffered event (already sent in bulk)")
		return
	}
	// The buffer holds stored objects undecoded: decode only what
	// goes out.
	event, ok := decodedForSend(event, subscription.resourceType, decodeDrain)
	if !ok {
		recordDrop(subscription, dropPathSendError, uid)
		return
	}
	if event, ok = sm.checkedForSend(subscription, uid, event); !ok {
		return
	}
	// The buffer keeps the last event per object (compression): an ADDED
	// followed by a MODIFIED is held as the MODIFIED. An object the client has
	// not got in this cycle must arrive as ADDED.
	if event.Type == "MODIFIED" && uid != "" && !delivered {
		event.Type = "ADDED"
	}
	if err := sm.sendEventToStream(subscription, event); err != nil {
		recordDrop(subscription, dropPathSendError, uid)
		return
	}
	updateBufferedSentRecord(subscription, uid, resourceVersion, event)
	if uid != "" && event.Type != "DELETED" {
		deliveredUIDs[uid] = struct{}{}
	}
	subscription.metricsMutex.Lock()
	subscription.bulkSyncMetrics.DeferredEventsSent++
	subscription.metricsMutex.Unlock()
}

// checkedForSend applies the filters to an event buffered unchecked — a
// registration's replay that the bulk sync's clear missed, or
// that sendReplay sends — on the object decodedForSend has decoded, so the
// check costs no decode of its own. An event checked when it was buffered
// passes as it is.
func (sm *SubscriptionManager) checkedForSend(
	subscription *Subscription,
	uid string,
	event ResourceEvent,
) (ResourceEvent, bool) {
	if event.TransitionApplied {
		return event, true
	}
	event, send := sm.applyMatchTransition(subscription, uid, event)
	event.TransitionApplied = true
	return event, send
}

func updateBufferedSentRecord(
	subscription *Subscription,
	uid, resourceVersion string,
	event ResourceEvent,
) {
	subscription.sentMutex.Lock()
	defer subscription.sentMutex.Unlock()
	subscription.clearPendingAddedLocked(uid) // sent here: drain, replay, repair
	if event.Type == "DELETED" {
		delete(subscription.sentObjects, uid)
		return
	}
	// A newer record stays: the live handler wrote it for an event still in
	// the queue, which goes out after this one (lowering it would only make
	// the next repair send that version again).
	if existing, ok := subscription.sentObjects[uid]; ok && rvGreater(existing.resourceVersion, resourceVersion) {
		return
	}
	namespace, name := extractNamespaceName(event.Object)
	subscription.sentObjects[uid] = sentRecord{
		resourceVersion: resourceVersion, namespace: namespace, name: name,
	}
}

func (sm *SubscriptionManager) pruneBulkSyncUIDs(
	subscription *Subscription,
	trigger string,
	previous map[string]sentRecord,
	delivered map[string]struct{},
) bool {
	if !sm.lifecycleConfig.Subscription.SelectorExitSynthesis || len(previous) == 0 {
		return true
	}
	prunedCount := 0
	for uid, record := range previous {
		if _, wasDelivered := delivered[uid]; wasDelivered {
			continue
		}
		if subscription.ctx.Err() != nil {
			sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"subscription_id": subscription.subscriptionID,
			}).Debug("Diff-prune aborted: subscription context cancelled")
			return false
		}
		event := ResourceEvent{
			Type: "DELETED", Object: sm.buildTombstone(subscription, uid, record),
			IsBulk: true, Timestamp: time.Now(),
		}
		if err := sm.sendEventToStream(subscription, event); err == nil {
			prunedCount++
			sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"subscription_id": subscription.subscriptionID, "uid": uid,
				"namespace": record.namespace, "name": record.name,
				"synthetic": true, "reason": "diff_prune",
			}).Debug("Synthesized DELETED for pruned UID")
		}
	}
	if prunedCount > 0 {
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.subscriptionID, "trigger": trigger,
			"pruned_count": prunedCount, "reason": "diff_prune",
		}).Info("Diff-prune complete")
	}
	return true
}

// ============================================================================
// UID & RV EXTRACTION
// ============================================================================

// extractUIDAndRV extracts the UID and ResourceVersion from a Kubernetes object.
func (sm *SubscriptionManager) extractUIDAndRV(obj any) (string, string) {
	if obj == nil {
		return "", ""
	}

	// Try unstructured.Unstructured
	if unstruct, ok := obj.(*unstructured.Unstructured); ok {
		uid := string(unstruct.GetUID())
		rv := unstruct.GetResourceVersion()
		return uid, rv
	}

	// Try map[string]any
	if objMap, ok := obj.(map[string]any); ok {
		if metadata, ok := objMap["metadata"].(map[string]any); ok {
			uid, _ := metadata["uid"].(string)
			rv, _ := metadata["resourceVersion"].(string)
			return uid, rv
		}
		return "", ""
	}

	// A stored compact object keeps its metadata undecoded.
	if accessor, err := meta.Accessor(obj); err == nil {
		return string(accessor.GetUID()), accessor.GetResourceVersion()
	}
	return "", ""
}

// ============================================================================
// DIFF-PRUNE HELPERS
// ============================================================================

// buildTombstone constructs a minimal *unstructured.Unstructured carrying just
// enough identity (apiVersion, kind, namespace, name, uid) for the client to
// find and remove the row. Used by diff-prune.
//
// kind derives from subscription.resourceType, which is the plural resource
// name (e.g. "pods") — accurate enough for current single-kind subscriptions.
// apiVersion is best-effort "v1"; the client-side renderer keys on uid for
// row identity so kind/apiVersion are informational. If subscriptions ever
// become multi-kind, revisit.
//
// Returns a FRESH *unstructured.Unstructured — not a mutation of any shared
// cached object.
func (sm *SubscriptionManager) buildTombstone(
	subscription *Subscription,
	uid string,
	rec sentRecord,
) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "v1",
			"kind":       subscription.resourceType,
			"metadata": map[string]any{
				"uid":       uid,
				"namespace": rec.namespace,
				"name":      rec.name,
			},
		},
	}
}
