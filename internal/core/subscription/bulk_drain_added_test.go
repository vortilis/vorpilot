// Package subscription - the bulk buffer's drain and the repair keep an
// object's ADDED: a client never gets a MODIFIED for an object it was not
// told of, whatever compressed the buffer or recorded the version first.
package subscription

import (
	"context"
	"testing"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func drainTestSetup(t *testing.T) (*SubscriptionManager, *Subscription, *MockServerStream) {
	t.Helper()
	sm := setupBatchTestManager(t)
	stream := &MockServerStream{ctx: context.Background()}
	sub := newRepairTestSubscription(stream)
	t.Cleanup(sub.cancel)
	return sm, sub, stream
}

// The buffer compressed an ADDED into the MODIFIED that followed it (an object
// created during the bulk sync, after its snapshot): it goes out as ADDED.
func TestDrain_CompressedModifiedOfNewObjectGoesOutAsAdded(t *testing.T) {
	sm, sub, stream := drainTestSetup(t)
	delivered := map[string]struct{}{}

	sm.processBufferedBulkEvent(sub, queuedLive("MODIFIED", createTestUnstructured("uid-1", "200", "pod-1")), delivered)

	expectEvents(t, extractEventTypes(stream.sentMessages), pbv1.ResourceUpdate_ADDED)
	if _, ok := delivered["uid-1"]; !ok {
		t.Error("the drained object should count as delivered (prune keeps it)")
	}
}

// The live handler queued a MODIFIED during the drain and recorded its newer
// version: the buffered ADDED is not a duplicate of an object the client has.
func TestDrain_AddedNotDroppedByLiveHandlerRecord(t *testing.T) {
	sm, sub, stream := drainTestSetup(t)
	setSent(sub, "uid-1", "300", "pod-1") // the live handler's record, event still queued

	sm.processBufferedBulkEvent(sub, queuedLive("ADDED", createTestUnstructured("uid-1", "200", "pod-1")), map[string]struct{}{})

	expectEvents(t, extractEventTypes(stream.sentMessages), pbv1.ResourceUpdate_ADDED)
}

// An object a chunk delivered in this cycle: an older buffered event is still
// a duplicate, and a newer MODIFIED stays MODIFIED.
func TestDrain_DeliveredObjectKeepsDedupAndModified(t *testing.T) {
	sm, sub, stream := drainTestSetup(t)
	setSent(sub, "uid-1", "200", "pod-1")
	delivered := map[string]struct{}{"uid-1": {}}

	sm.processBufferedBulkEvent(sub, queuedLive("MODIFIED", createTestUnstructured("uid-1", "200", "pod-1")), delivered)
	if len(stream.sentMessages) != 0 {
		t.Fatalf("a duplicate of a delivered version was sent: %v", sentRVs(stream.sentMessages))
	}
	sm.processBufferedBulkEvent(sub, queuedLive("MODIFIED", createTestUnstructured("uid-1", "300", "pod-1")), delivered)
	expectEvents(t, extractEventTypes(stream.sentMessages), pbv1.ResourceUpdate_MODIFIED)
}

// The live handler marks the ADDED before queueing it: the event loop may take
// the event at once, and a mark set afterwards would stay behind.
func TestLiveHandler_MarksAddedBeforeQueueing(t *testing.T) {
	_, sub, handler, _ := pendingAddedTestSetup(t)
	sub.eventChannel = make(chan ResourceEvent) // unbuffered: TrySendEvent fails at once

	handler.sendLiveEvent(queuedLive("ADDED", createTestUnstructured("uid-1", "100", "pod-1")))
	if hasPendingAdded(sub, "uid-1") {
		t.Fatal("a mark of an ADDED that was not queued should be dropped")
	}

	sub.eventChannel = make(chan ResourceEvent, 1)
	handler.sendLiveEvent(queuedLive("ADDED", createTestUnstructured("uid-1", "100", "pod-1")))
	queued := <-sub.eventChannel
	if queued.Type != "ADDED" || !hasPendingAdded(sub, "uid-1") {
		t.Fatalf("queued %s, mark present %v: want ADDED with its mark", queued.Type, hasPendingAdded(sub, "uid-1"))
	}
}

// The repair sent the object as ADDED (its mark went with it); the queued ADDED
// of the same version is then a duplicate, an older one too.
func TestRepair_QueuedAddedAfterRepairAddedIsSkipped(t *testing.T) {
	sm, sub, stream := drainTestSetup(t)
	setSent(sub, "uid-1", "200", "pod-1") // the repair's record of the ADDED it sent

	sm.processSubscriptionEvent(sub, queuedLive("ADDED", createTestUnstructured("uid-1", "200", "pod-1")))
	sm.processSubscriptionEvent(sub, queuedLive("ADDED", createTestUnstructured("uid-1", "100", "pod-1")))
	if len(stream.sentMessages) != 0 {
		t.Fatalf("a duplicate ADDED went out: %v", sentRVs(stream.sentMessages))
	}
}

// The drain does not lower a newer record the live handler wrote for an event
// still in the queue.
func TestDrain_KeepsNewerLiveRecord(t *testing.T) {
	sm, sub, _ := drainTestSetup(t)
	setSent(sub, "uid-1", "300", "pod-1")

	sm.processBufferedBulkEvent(sub, queuedLive("ADDED", createTestUnstructured("uid-1", "200", "pod-1")), map[string]struct{}{})
	if rv, _ := sentRV(sub, "uid-1"); rv != "300" {
		t.Errorf("record = %s after the drain, want the newer 300 kept", rv)
	}
}

// The repair finds a record whose ADDED is still queued (pendingAdded): the
// client does not have the object, so the repair sends ADDED.
func TestRepair_SendsAddedForQueuedAdded(t *testing.T) {
	sub := newRepairTestSubscription(&MockServerStream{ctx: context.Background()})
	defer sub.cancel()
	setSent(sub, "uid-1", "100", "pod-1")
	sub.sentMutex.Lock()
	sub.markPendingAddedLocked("uid-1", "100")
	sub.sentMutex.Unlock()

	got := runRepair(t, sub, []interface{}{createTestUnstructured("uid-1", "200", "pod-1")})
	expectEvents(t, got, pbv1.ResourceUpdate_ADDED)
}
