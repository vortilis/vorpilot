// Package subscription - repair of a subscription against the informer cache.
//
// The repair replaced the periodic full bulk sync, which resent all objects to
// the client once a minute. Watch breaks and relists are handled by
// client-go, an informer error by the recovery bulk sync; the client can fall
// behind the cache only because of losses inside Scout: an event did not fit
// into the subscription channel, the HybridBuffer evicted a UID, a send to the
// stream failed. Such places mark the UID (markDirty), and after RepairDelay
// the repair sends the difference between the cache and sentObjects. On a
// timer (RepairInterval) it also guards against paths that marked nothing.
//
// The repair runs in the subscription's event loop goroutine — serialized with
// the live events from the eventChannel and with the bulk sync.
// BULK_SYNC_START/END are not sent: the client gets plain ADDED/MODIFIED/DELETED.
package subscription

import (
	"time"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/internal/observability/perf"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Event loss paths — the path label of scout_subscription_events_dropped_total.
const (
	dropPathLive       = "live"        // a live event did not fit into the subscription channel
	dropPathEnrichment = "enrichment"  // an enricher event did not fit into the channel
	dropPathBulkBuffer = "bulk_buffer" // the HybridBuffer evicted a UID during a bulk sync
	dropPathSendError  = "send_error"  // the send to the stream failed
)

// Repair triggers and outcomes — labels of scout_subscription_repair_total.
const (
	repairTriggerPeriodic = "periodic"
	repairTriggerDropped  = "dropped"

	repairOutcomeClean    = "clean"    // no divergence
	repairOutcomeRepaired = "repaired" // something was sent
	repairOutcomeResync   = "resync"   // more losses than the subscription remembers: recovery bulk sync
	repairOutcomeSkipped  = "skipped"  // the cache is not ready or in error
)

// recordDrop marks a lost subscription event: a per-path counter and the UID
// for the repair. An empty uid (an event without an object) puts the
// subscription into recovery. A closed subscription loses nothing: its channel
// and stream are closed on purpose.
func recordDrop(subscription *Subscription, path, uid string) {
	if subscription.ctx.Err() != nil {
		return
	}
	perf.SubscriptionEventsDropped.WithLabelValues(path).Inc()
	subscription.markDirty(uid)
}

// drainQueuedEvents sends the events already in the eventChannel — no more than
// there were on entry. Called from the event loop before the repair snapshot
// and the bulk sync: otherwise the snapshot sends a version newer than the one
// waiting in the queue, and the queue then rolls the client back to the old one
// (or brings back a deleted row), and the repair no longer sees it —
// sentObjects matches the cache.
func (sm *SubscriptionManager) drainQueuedEvents(subscription *Subscription) {
	for n := len(subscription.eventChannel); n > 0; n-- {
		select {
		case event := <-subscription.eventChannel:
			sm.processSubscriptionEvent(subscription, event)
		default:
			return
		}
	}
}

// supersededQueuedEvent is a live ADDED/MODIFIED from the queue whose version
// is older than the one recorded in sentObjects: a newer one was already sent
// by the repair or the bulk sync (an event the informer delivered to the
// handler after the snapshot). Sending it would roll the client back. The
// record is fresher than the event in the normal flow too, when a newer event
// of the same object follows in the queue: skipping the intermediate version
// is safe for a MODIFIED, not for an ADDED: the client would get the object's
// next version without ever having been told of it. So an ADDED still marked
// pending at its own version — nothing but its own newer events touched the
// record — goes out, and the MODIFIED follows it. An ADDED whose mark a bulk
// sync or repair cleared (they sent the object), or an older ADDED of the same
// object (a re-entry into the filter queued behind it), is skipped as before.
// A missing record is no reason to skip: the handler writes sentObjects after
// queueing.
func (sm *SubscriptionManager) supersededQueuedEvent(subscription *Subscription, event ResourceEvent) bool {
	if !event.TransitionApplied || (event.Type != "ADDED" && event.Type != "MODIFIED") {
		return false
	}
	uid, rv := sm.extractUIDAndRV(event.Object)
	if uid == "" || rv == "" {
		return false
	}
	if event.Type == "ADDED" && subscription.takePendingAdded(uid, rv) {
		return false
	}
	subscription.sentMutex.RLock()
	record, ok := subscription.sentObjects[uid]
	subscription.sentMutex.RUnlock()
	if !ok {
		return false
	}
	// An unmarked ADDED at the recorded version: a repair or bulk sync sent
	// exactly this object (its mark went with that send) — a second ADDED
	// would be a duplicate.
	if event.Type == "ADDED" && record.resourceVersion == rv {
		return true
	}
	return rvGreater(record.resourceVersion, rv)
}

// markPendingAddedLocked marks uid's ADDED at resourceVersion as queued and
// not yet taken by the event loop. Caller holds sentMutex for writing.
func (s *Subscription) markPendingAddedLocked(uid, resourceVersion string) {
	if s.pendingAdded == nil {
		s.pendingAdded = make(map[string]string)
	}
	s.pendingAdded[uid] = resourceVersion
}

// clearPendingAddedLocked drops uid's mark: the object was sent by a writer of
// its own, or deleted. The map goes back to nil once empty. Caller holds
// sentMutex for writing.
func (s *Subscription) clearPendingAddedLocked(uid string) {
	if s.pendingAdded == nil {
		return
	}
	delete(s.pendingAdded, uid)
	if len(s.pendingAdded) == 0 {
		s.pendingAdded = nil
	}
}

// unmarkPendingAdded drops the mark of an ADDED that was not queued after all,
// unless a newer ADDED marked the object meanwhile.
func (s *Subscription) unmarkPendingAdded(uid, resourceVersion string) {
	s.sentMutex.Lock()
	defer s.sentMutex.Unlock()
	if s.pendingAdded[uid] == resourceVersion {
		s.clearPendingAddedLocked(uid)
	}
}

// takePendingAdded removes uid's mark when it is for resourceVersion and
// reports whether it was. The read lock answers the usual case — no ADDED in
// flight — without contention.
func (s *Subscription) takePendingAdded(uid, resourceVersion string) bool {
	s.sentMutex.RLock()
	marked, ok := s.pendingAdded[uid]
	s.sentMutex.RUnlock()
	if !ok || marked != resourceVersion {
		return false
	}
	s.sentMutex.Lock()
	defer s.sentMutex.Unlock()
	if s.pendingAdded[uid] != resourceVersion {
		return false
	}
	s.clearPendingAddedLocked(uid)
	return true
}

// markDirty remembers a UID whose event the client did not get, and wakes the
// event loop. Beyond maxDirty UIDs (or without a UID) the subscription
// remembers only the fact of overflow — the repair then starts a recovery bulk
// sync. Thread-safe.
func (s *Subscription) markDirty(uid string) {
	s.dirtyMu.Lock()
	if uid == "" || len(s.dirtyUIDs) >= s.maxDirty {
		s.dirtyOverflow = true
	} else {
		if s.dirtyUIDs == nil {
			s.dirtyUIDs = make(map[string]struct{})
		}
		s.dirtyUIDs[uid] = struct{}{}
	}
	s.dirtyMu.Unlock()
	select {
	case s.repairSignal <- struct{}{}:
	default: // a signal is already waiting for the event loop
	}
}

// takeDirty takes the marked UIDs and the overflow flag, resetting them.
func (s *Subscription) takeDirty() (map[string]struct{}, bool) {
	s.dirtyMu.Lock()
	defer s.dirtyMu.Unlock()
	dirty, overflow := s.dirtyUIDs, s.dirtyOverflow
	s.dirtyUIDs, s.dirtyOverflow = nil, false
	return dirty, overflow
}

// repairCandidate is a snapshot object that the repair will send again.
type repairCandidate struct {
	index int
	// wasSent: the client has the object — in sentObjects and not an ADDED
	// still in the queue (pendingAdded): MODIFIED, otherwise ADDED.
	wasSent bool
}

// repairPlan is what the repair will send: snapshot objects and the UIDs that vanished from the cache.
type repairPlan struct {
	candidates []repairCandidate
	vanished   map[string]sentRecord
}

func (p repairPlan) empty() bool { return len(p.candidates) == 0 && len(p.vanished) == 0 }

// restoreDirty puts back the marks that the repair took but did not process.
func (s *Subscription) restoreDirty(dirty map[string]struct{}, overflow bool) {
	s.dirtyMu.Lock()
	defer s.dirtyMu.Unlock()
	s.dirtyOverflow = s.dirtyOverflow || overflow
	for uid := range dirty {
		if len(s.dirtyUIDs) >= s.maxDirty {
			s.dirtyOverflow = true
			return
		}
		if s.dirtyUIDs == nil {
			s.dirtyUIDs = make(map[string]struct{})
		}
		s.dirtyUIDs[uid] = struct{}{}
	}
}

// resyncWait is how long to wait before a recovery bulk sync on overflow: no
// more often than once per ResyncGap from the start of the previous bulk sync.
// A slow client loses events again and again, and without a pause the
// recoveries would follow one another.
func (sm *SubscriptionManager) resyncWait(subscription *Subscription) time.Duration {
	subscription.metricsMutex.RLock()
	lastStart := subscription.bulkSyncMetrics.BulkSyncStartTime
	subscription.metricsMutex.RUnlock()
	elapsed := time.Since(lastStart)
	if gap := sm.lifecycleConfig.SubscriptionRepair.ResyncGap; elapsed < gap {
		return gap - elapsed
	}
	return 0
}

// repairSubscription reconciles a subscription with the cache and sends the
// difference. Called only from the subscription's event loop. Returns after
// how long to repeat the repair (0 — not needed): the cache is not ready yet,
// or it is too early for a recovery on overflow.
func (sm *SubscriptionManager) repairSubscription(
	subscription *Subscription,
	source informer.Source,
	trigger string,
) time.Duration {
	sm.drainQueuedEvents(subscription)
	if source == nil || source.IsInError() {
		// When the informer recovers, a recovery bulk sync comes — it
		// sends everything, the marks are not needed.
		subscription.takeDirty()
		perf.SubscriptionRepairs.WithLabelValues(trigger, repairOutcomeSkipped).Inc()
		return 0
	}
	retry := sm.lifecycleConfig.SubscriptionRepair.Delay
	if !source.HasSynced() { // for example, a new namespace of a NamespaceSetInformer
		perf.SubscriptionRepairs.WithLabelValues(trigger, repairOutcomeSkipped).Inc()
		return retry
	}
	dirty, overflow := subscription.takeDirty()
	if overflow {
		if wait := sm.resyncWait(subscription); wait > 0 {
			subscription.restoreDirty(dirty, true)
			perf.SubscriptionRepairs.WithLabelValues(trigger, repairOutcomeSkipped).Inc()
			return wait
		}
		perf.SubscriptionRepairs.WithLabelValues(trigger, repairOutcomeResync).Inc()
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.subscriptionID, "trigger": trigger,
		}).Info("Too many dropped events to repair, requesting recovery bulk sync")
		select {
		case subscription.resyncSignal <- struct{}{}:
		default: // a recovery is already requested
		}
		return 0
	}
	snapshot := informer.TakeSnapshot(source)
	if snapshot.Missing() {
		subscription.restoreDirty(dirty, false)
		perf.SubscriptionRepairs.WithLabelValues(trigger, repairOutcomeSkipped).Inc()
		return retry
	}
	plan := sm.planRepair(subscription, snapshot, dirty)
	if plan.empty() {
		perf.SubscriptionRepairs.WithLabelValues(trigger, repairOutcomeClean).Inc()
		return 0
	}
	sent := sm.sendRepairCandidates(subscription, snapshot, plan.candidates)
	sent += sm.sendVanished(subscription, source, plan.vanished)
	outcome := repairOutcomeClean
	if sent > 0 {
		outcome = repairOutcomeRepaired
	}
	perf.SubscriptionRepairs.WithLabelValues(trigger, outcome).Inc()
	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": subscription.subscriptionID, "trigger": trigger,
		"dirty": len(dirty), "candidates": len(plan.candidates),
		"vanished": len(plan.vanished), "sent": sent,
	}).Debug("Subscription repaired")
	return 0
}

// planRepair compares the snapshot with sentObjects by metadata, without
// decoding. Under sentMutex.RLock only the comparison is done: decoding and
// sending come after, so the live event handler is not held up.
//
// An object is sent again if:
//   - it is in sentObjects and the version in the cache is newer (an event was
//     lost). A version in sentObjects newer than the snapshot means the event
//     is still in the queue, the loop will send it;
//   - its UID is marked (a lost enricher event of the same version);
//     an object whose ADDED is still in the queue (pendingAdded) goes out as
//     ADDED, not MODIFIED;
//   - it is not in sentObjects, and the subscription has no filters (as in the
//     bulk sync — everything) or the UID is marked. With filters, unmarked
//     objects are not checked: that would need decoding the whole cache for
//     MatchesEvent.
//
// A UID in sentObjects that is not in the snapshot is a lost DELETED.
func (sm *SubscriptionManager) planRepair(
	subscription *Subscription,
	snapshot informer.CacheSnapshot,
	dirty map[string]struct{},
) repairPlan {
	filtered := subscription.GetResourceFilters() != nil
	var plan repairPlan
	subscription.sentMutex.RLock()
	defer subscription.sentMutex.RUnlock()
	matchedSent := 0
	for i := 0; i < snapshot.Len(); i++ {
		uid, rv, _, _ := snapshot.Meta(i)
		if uid == "" || rv == "" {
			continue
		}
		record, wasSent := subscription.sentObjects[uid]
		_, isDirty := dirty[uid]
		// A record of an ADDED still in the queue is not an object the client
		// has: the repair sends it as ADDED, and the queued ADDED, now older or
		// equal to the sent version and unmarked, is skipped as a duplicate.
		_, addedQueued := subscription.pendingAdded[uid]
		if wasSent {
			matchedSent++
		}
		switch {
		case wasSent && (isDirty || shouldSend(rv, record.resourceVersion)):
			plan.candidates = append(plan.candidates, repairCandidate{index: i, wasSent: !addedQueued})
		case !wasSent && (isDirty || !filtered):
			plan.candidates = append(plan.candidates, repairCandidate{index: i})
		}
	}
	if matchedSent < len(subscription.sentObjects) {
		plan.vanished = vanishedRecords(snapshot, subscription.sentObjects)
	}
	return plan
}

// vanishedRecords returns the sent records whose UID is not in the snapshot.
// Called only when there are such records: the snapshot's UID set is built
// only then.
func vanishedRecords(snapshot informer.CacheSnapshot, sent map[string]sentRecord) map[string]sentRecord {
	inSnapshot := make(map[string]struct{}, snapshot.Len())
	for i := 0; i < snapshot.Len(); i++ {
		if uid, _, _, _ := snapshot.Meta(i); uid != "" {
			inSnapshot[uid] = struct{}{}
		}
	}
	vanished := make(map[string]sentRecord)
	for uid, record := range sent {
		if _, ok := inSnapshot[uid]; !ok {
			vanished[uid] = record
		}
	}
	return vanished
}

// sendRepairCandidates decodes and sends the snapshot objects; filters go
// through applyMatchTransition (leaving a filter yields DELETED). Returns the
// number of events sent; on a send error it stops and the UID is marked.
func (sm *SubscriptionManager) sendRepairCandidates(
	subscription *Subscription,
	snapshot informer.CacheSnapshot,
	candidates []repairCandidate,
) int {
	sent := 0
	for _, candidate := range candidates {
		if subscription.ctx.Err() != nil {
			return sent
		}
		obj := snapshot.Object(candidate.index)
		if obj == nil {
			continue
		}
		eventType := "ADDED"
		if candidate.wasSent {
			eventType = "MODIFIED"
		}
		uid, rv := sm.extractUIDAndRV(obj)
		event, send := sm.applyMatchTransition(subscription, uid,
			ResourceEvent{Type: eventType, Object: obj, Timestamp: time.Now()})
		if !send {
			continue
		}
		if err := sm.sendEventToStream(subscription, event); err != nil {
			recordDrop(subscription, dropPathSendError, uid)
			return sent
		}
		updateBufferedSentRecord(subscription, uid, rv, event)
		perf.SubscriptionRepairObjects.WithLabelValues(repairAction(event.Type)).Inc()
		sent++
	}
	return sent
}

// sendVanished sends DELETED for the UIDs that vanished from the cache. If the
// cache already holds an object under the same key:
//   - the same UID — it came back after the snapshot (its ADDED is in the
//     queue): skip;
//   - another UID — recreated with the same name (as with a StatefulSet pod):
//     the record of the old UID is just removed. DELETED is not sent: the
//     client keys rows by namespace/name and would remove the new object's row.
func (sm *SubscriptionManager) sendVanished(
	subscription *Subscription,
	source informer.Source,
	vanished map[string]sentRecord,
) int {
	sent := 0
	for uid, record := range vanished {
		if subscription.ctx.Err() != nil {
			return sent
		}
		cachedUID, found, _ := source.GetCachedFieldByKey(objectKey(record.namespace, record.name), "metadata", "uid")
		if found {
			if cachedUID != uid {
				subscription.sentMutex.Lock()
				delete(subscription.sentObjects, uid)
				subscription.clearPendingAddedLocked(uid)
				subscription.sentMutex.Unlock()
			}
			continue
		}
		event := ResourceEvent{
			Type: "DELETED", Object: sm.buildTombstone(subscription, uid, record), Timestamp: time.Now(),
		}
		if err := sm.sendEventToStream(subscription, event); err != nil {
			recordDrop(subscription, dropPathSendError, uid)
			return sent
		}
		subscription.sentMutex.Lock()
		delete(subscription.sentObjects, uid)
		subscription.clearPendingAddedLocked(uid)
		subscription.sentMutex.Unlock()
		perf.SubscriptionRepairObjects.WithLabelValues(repairAction("DELETED")).Inc()
		sent++
	}
	return sent
}

// objectKey is the informer cache key: "namespace/name" or "name".
func objectKey(namespace, name string) string {
	if namespace == "" {
		return name
	}
	return namespace + "/" + name
}

func repairAction(eventType string) string {
	switch eventType {
	case "ADDED":
		return "added"
	case "DELETED":
		return "deleted"
	default:
		return "modified"
	}
}
